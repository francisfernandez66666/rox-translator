// ============ llm_key_probe.go · 上游凭证可用性探针（工单152 批 F1/F2/F3）============
//
// 为什么要另开一个字段：/api/health 的 `llm_global_key` 按 AGENTS §一·3 是**来源锚点契约**
// （ok / placeholder），它只回答"这把 Key 是不是启动期生成的占位串"，**不回答"它还能不能用"**。
// 2026-12 现网事故里 Key 已经死了两天，而健康面一直回 ok——这就是"一次成功掩盖了一次不可用"。
//
// 本探针新增独立状态词 `llm_key_probe` ∈ ok / invalid / unreachable / unknown：
//   - ok          ：GET {base}/models 回 200；
//   - invalid     ：**仅** 401/403（确定是凭证问题）；
//   - unreachable ：404/429/5xx/网络错误/超时（fail-open，**不许**把配额紧或网关没这个端点
//     判成"你的 Key 坏了"——那会让建单口在全网拒客）；
//   - unknown     ：从未探过 / TTL=0 / 刚换 Key。
//
// 三条硬口径（方案 F2）：
//  1. 探测**不阻塞** /api/health：healthcheck 只读缓存，首次读触发后台异步探，本次回 unknown；
//  2. 缓存**按 Key 指纹键控**，不只按 TTL：换 Key 后立即回 unknown（放行），绝不拿旧 invalid 拒单；
//  3. 只出状态词与 `llm_key_probe_checked_at`（Unix 秒），**绝不出** base/model/Key/长度
//     （本端点匿名可达，与 dispatch 同口径）。
package api

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"translator/internal/llm"
)

// 探针状态词（对外契约，逐字钉在 health_llmkeyprobe_test.go）。
const (
	llmKeyProbeOK          = "ok"
	llmKeyProbeInvalid     = "invalid"
	llmKeyProbeUnreachable = "unreachable"
	llmKeyProbeUnknown     = "unknown"
)

// llmKeyProbeEntry 一份探测缓存。
// fp 是**当时探的那把 Key** 的指纹：读时先比指纹，不同立即按 unknown 处理并重探。
type llmKeyProbeEntry struct {
	fp        string
	status    string
	checkedAt int64 // Unix 秒；0＝从未探过
}

// 探针的进程级缓存状态：当前档位、在途指纹、代次（reset 作废在途枪用）。
var (
	llmKeyProbeMu       sync.Mutex
	llmKeyProbeCur      llmKeyProbeEntry
	llmKeyProbeInflight string // 正在后台探的指纹（防同一把 Key 并发重拨）
	// ★ 代次：每次 reset（换 Key / 测试夹具重建）自增。异步探测回写时只认**触发时的代次**，
	// 否则上一把 Key 的在途枪会在 reset 之后落地，把新缓存写进旧指纹的状态——
	// 表现是「等到了状态却立刻被判 unknown」的偶发红（本批健康面测试实测踩到）。
	llmKeyProbeGen uint64
)

// llmKeyProbeTTL 探测缓存有效期：env LLM_KEY_PROBE_TTL_SEC，默认 300s，钳 0–3600。
// 0 是**真实档位**＝不探测（只报 unknown，回滚档）——所以必须走 Atoi + n>=0，
// 禁止 envPositiveInt（它把 0 当非法回默认，这一档在 env 上就按不下去）。
func llmKeyProbeTTL() time.Duration {
	v := strings.TrimSpace(os.Getenv("LLM_KEY_PROBE_TTL_SEC"))
	if v == "" {
		return 300 * time.Second
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 300 * time.Second
	}
	if n > 3600 {
		n = 3600
	}
	return time.Duration(n) * time.Second
}

// llmKeyProbeState 读探针状态（status, checkedAt Unix 秒）。
// 语义严格照方案 F2：
//   - 无 Key / 无 base ⇒ unknown,0（没有可探的对端）；
//   - TTL=0 ⇒ unknown,0（回滚档）；
//   - 指纹不同 ⇒ unknown,0 并异步重探（换 Key 后立即 fail-open）；
//   - 指纹相同、未过期 ⇒ 缓存；
//   - 指纹相同、已过期 ⇒ **返回缓存**并异步重探（stale-while-revalidate），checkedAt 不自增
//     （L3 D1 据此判"探针是不是坏了"）。
func (s *Server) llmKeyProbeState(ctx context.Context) (string, int64) {
	if s == nil {
		return llmKeyProbeUnknown, 0
	}
	snap := s.liveLLM(ctx)
	key := snap.OnlineAPIKey
	base := snap.OnlineAPIBase
	if key == "" || strings.TrimSpace(base) == "" {
		return llmKeyProbeUnknown, 0
	}
	ttl := llmKeyProbeTTL()
	if ttl <= 0 {
		return llmKeyProbeUnknown, 0
	}
	fp := llm.KeyFingerprint(key)

	llmKeyProbeMu.Lock()
	cur := llmKeyProbeCur
	llmKeyProbeMu.Unlock()

	if cur.fp != fp {
		// 换 Key / 水合翻档 / 首次读：立即 unknown（放行），后台重探。
		s.triggerLLMKeyProbe(base, key, fp)
		return llmKeyProbeUnknown, 0
	}
	if cur.status == "" {
		s.triggerLLMKeyProbe(base, key, fp)
		return llmKeyProbeUnknown, 0
	}
	if time.Since(time.Unix(cur.checkedAt, 0)) >= ttl {
		// 过期：stale-while-revalidate。本次仍回缓存，checkedAt 不变。
		s.triggerLLMKeyProbe(base, key, fp)
	}
	return cur.status, cur.checkedAt
}

// llmKeyProbeStatus F3 用：只取状态词（建单预检不需要 checkedAt）。
func (s *Server) llmKeyProbeStatus(ctx context.Context) string {
	st, _ := s.llmKeyProbeState(ctx)
	return st
}

// triggerLLMKeyProbe 异步探一次（不阻塞调用方，同一指纹只允许一枪在途）。
func (s *Server) triggerLLMKeyProbe(base, key, fp string) {
	llmKeyProbeMu.Lock()
	if llmKeyProbeInflight == fp {
		llmKeyProbeMu.Unlock()
		return
	}
	llmKeyProbeInflight = fp
	gen := llmKeyProbeGen
	llmKeyProbeMu.Unlock()

	go func() {
		status := probeLLMKey(base, key)
		llmKeyProbeMu.Lock()
		// 代次不符 ⇒ 这枪是 reset 之前发出的旧结果，直接丢弃，不许污染新缓存。
		if gen == llmKeyProbeGen {
			llmKeyProbeCur = llmKeyProbeEntry{fp: fp, status: status, checkedAt: time.Now().Unix()}
			if llmKeyProbeInflight == fp {
				llmKeyProbeInflight = ""
			}
		}
		llmKeyProbeMu.Unlock()
	}()
}

// probeLLMKey 真拨一次 GET {base}/models。
//
// 状态映射只有一档判"可用性"：200 ⇒ ok；**仅 401/403 ⇒ invalid**；
// 其余（404/429/5xx/网络错误/超时）⇒ unreachable（fail-open）。
// ⚠️ 探针拿到 429 说的是"配额紧"，不是"凭证坏"——记成 invalid 会让建单口在配额紧张时拒客。
func probeLLMKey(base, key string) string {
	url := strings.TrimRight(strings.TrimSpace(base), "/") + "/models"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return llmKeyProbeUnreachable
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "LangCross-KeyProbe/1.0")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return llmKeyProbeUnreachable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return llmKeyProbeOK
	case http.StatusUnauthorized, http.StatusForbidden:
		return llmKeyProbeInvalid
	default:
		return llmKeyProbeUnreachable
	}
}

// resetLLMKeyProbe 测试/换库用：清空缓存与在途标记（生产零调用）。
func resetLLMKeyProbe() {
	llmKeyProbeMu.Lock()
	llmKeyProbeCur = llmKeyProbeEntry{}
	llmKeyProbeInflight = ""
	// 作废所有在途枪：它们回写时因代次不符被丢弃。
	llmKeyProbeGen++
	llmKeyProbeMu.Unlock()
}
