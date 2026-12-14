// ============ upstream_preflight.go · F3 建单预检（2026-12-13 工单152）============
//
// 职责：建单前读一次 `llm_key_probe`（与 /api/health 共用同一份缓存），
// 只有「**确定无效**」（探针只认 401/403）才拒单；其余一律放行。
//
// 为什么这一档必须是软档（fail-open）：
//   - unknown   ：还没探过 / TTL=0 / 运营刚换 Key（指纹变了）——任何一次网络抖动或一次换 Key
//     都不许把产品入口摘掉（AGENTS §一·10「新增防护不拿可用性交押金」）；
//   - unreachable：404/429/5xx/超时——这些说的是"这个网关没有 /models 端点 / 配额紧 / 对端慢"，
//     拿它拒单会在配额紧张时拒掉全部客户，方向反了；
//   - invalid   ：401/403 是**唯一**能确定"这把 Key 不能用了"的证据，此时建单必然在翻译阶段
//     全额失败并扣客户等待时间，提前拒单才是对客户负责。
//
// 两条配套纪律：
//  1. 错误码必须是 `ErrUpstreamCredentialInvalid` → **503**（同 ErrServiceUnavailable 一档）。
//     403 会被读成"你没有权限"、400 会被读成"你的请求有问题"，两个方向都把平台自己的故障
//     说成客户的问题，而真凶（换 Key）反而没人去看。
//  2. 文案里**不写具体状态码**（探针只存状态词；写死 401 会在实际是 403 时把排障指向错的方向）。
//
// 开关：env `UPSTREAM_PREFLIGHT` > `system_config.upstream_preflight` > 默认 on；
// `0/off` 关闭 F3。脏值与 seo_route_meta 同口径——**一律不表态**，落到下一档，
// 因为手滑打错一个字母就把整条建单链的预检关掉，比读成"开启"坏得多。
package api

import (
	"context"
	"os"
	"strings"

	apierrors "translator/internal/errors"
)

// 建单预检的档位与错误文案常量（对外不可变契约）。
const (
	// envUpstreamPreflight 部署级急救开关（换二进制也不影响它）。
	envUpstreamPreflight = "UPSTREAM_PREFLIGHT"
	// configUpstreamPreflight 库档开关（运营不发版、不重启即可关闭 F3）。
	configUpstreamPreflight = "upstream_preflight"
)

// upstreamPreflightMessage 对外唯一文案（逐字钉在 ticket_preflight_gate_test.go）。
// 只说明"这次没开始处理、去找运营换 Key"，不承诺何时恢复、不出任何内部字段。
const upstreamPreflightMessage = "上游凭证无效，本次未开始处理，请联系运营更换密钥"

// upstreamPreflightEnvDeclared 解析 env 档表态。返回 (是否表态, 表态后的开关值)。
// 复用 seo_meta.go 的 seoFlagTruthy／seoFlagFalsy 两套取值口径——布尔开关在本包只有这一份
// "什么是 true/false"的定义（多抄一份＝迟早分叉，AGENTS §一「多把尺子」同族）。
func upstreamPreflightEnvDeclared() (declared, enabled bool) {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(envUpstreamPreflight)))
	switch {
	case v == "":
		return false, true
	case seoFlagFalsy[v]:
		return true, false
	case seoFlagTruthy[v]:
		return true, true
	default:
		// 非法值不表态：与 seo_route_meta 的「脏值回落默认档」同口径。
		return false, true
	}
}

// upstreamPreflightEnabled 建单预检总开关（env > system_config > 默认开）。
// 参数无：库档读 s.Store，nil Store（单测/无库启动）只按 env 与默认档。
func (s *Server) upstreamPreflightEnabled() bool {
	if declared, on := upstreamPreflightEnvDeclared(); declared {
		return on
	}
	if s != nil && s.Store != nil {
		if v, err := s.Store.GetConfig(configUpstreamPreflight); err == nil {
			val := strings.ToLower(strings.TrimSpace(v))
			if seoFlagFalsy[val] {
				return false
			}
			// 显式 truthy 与脏值一样回到默认开（不额外许诺，也不因脏值关掉预检）。
		}
	}
	return true
}

// preflightUpstreamCredential 建单前的凭证预检。
// 参数 ctx: 请求上下文（只用于日志 trace_id；探测本身是异步的，不在请求内拨网络）。
// 返回: nil＝放行；非 nil＝该拒单的 APIError（调用方一律走 s.writeError）。
//
// ★ 判据只有一条：缓存状态 == invalid。unknown/unreachable/ok 全部放行——
//
//	把"没探到"判成"坏了"就是这一族最坏的形态（一次抖动摘掉全站建单）。
func (s *Server) preflightUpstreamCredential(ctx context.Context) *apierrors.APIError {
	if s == nil || !s.upstreamPreflightEnabled() {
		return nil
	}
	if s.llmKeyProbeStatus(ctx) != llmKeyProbeInvalid {
		return nil
	}
	return apierrors.New(apierrors.ErrUpstreamCredentialInvalid, upstreamPreflightMessage)
}
