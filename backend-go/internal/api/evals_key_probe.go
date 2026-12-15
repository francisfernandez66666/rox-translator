// ============ evals_key_probe.go · evals 各档 Judge Key 的健康观测（工单153 E 条）============
//
// 与 llm_key_probe 的分工：那一格探全局快照 Key，本格探 stage_models.review_evals 评分腿专用 Key。
// 工单153 现网形态＝全局探针 ok、评分腿 401 静默失败——本格让那把失效 Key 在健康面可见。
//
// 三条硬口径（与 llm_key_probe 同构，复用 probeLLMKey 与四态词，不复制第二把尺）：
//  1. 探测不阻塞 /api/health：只读缓存，首次/过期后台异步探，本次回 unknown；
//  2. 缓存按 Key 指纹键控：换 Key 立即回 unknown（放行），绝不拿旧 invalid 拒单；
//  3. 只出状态词与 evals_key_probe_checked_at（Unix 秒），绝不出 base/model/Key/长度。
//
// 解析不到独立档（未配 stage_models.review_evals ⇒ 继承全局）时按 unknown 放行，
// 不改变现有行为；taskType 固定 "review"（工单153 失效的是 review_evals 档）。
// EVALS_KEY_PROBE=0 ⇒ handleHealth 不输出这两个字段（回退到当前健康面）。
// =============================================
package api

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"translator/internal/evals"
	"translator/internal/llm"
)

// evalsKeyProbeEntry 一份 Judge 档探测缓存。fp 是当时探的那把 Key 的指纹。
type evalsKeyProbeEntry struct {
	fp        string
	status    string
	checkedAt int64
}

// evals 档探针的进程级缓存状态：当前档位、在途指纹、代次（reset 作废在途枪）。
var (
	evalsKeyProbeMu       sync.Mutex
	evalsKeyProbeCur      evalsKeyProbeEntry
	evalsKeyProbeInflight string
	evalsKeyProbeGen      uint64
)

// evalsKeyProbeEnabled 健康面 evals 档观测开关（默认开）。
func evalsKeyProbeEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("EVALS_KEY_PROBE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// evalsKeyProbeTTL 探测缓存有效期：env EVALS_KEY_PROBE_TTL_SEC，默认 300s，钳 0–3600。
// 与 llm_key_probe 同款：0 是真实档位（不探测，只报 unknown），走 Atoi + n>=0。
func evalsKeyProbeTTL() time.Duration {
	v := strings.TrimSpace(os.Getenv("EVALS_KEY_PROBE_TTL_SEC"))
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

// evalsKeyProbeState 读 review_evals 档探针状态（status, checkedAt Unix 秒）。
// 语义与 llmKeyProbeState 同构；差别只在取键走 evals.ResolveJudgeForProbe（复用 resolveJudge）。
func (s *Server) evalsKeyProbeState(ctx context.Context) (string, int64) {
	if s == nil || !evalsKeyProbeEnabled() {
		return llmKeyProbeUnknown, 0
	}
	cred := evals.ResolveJudgeForProbe(s.Cfg, s.Store, "review")
	if !cred.Configured || cred.Key == "" || strings.TrimSpace(cred.Base) == "" {
		return llmKeyProbeUnknown, 0 // 未独立配该档 ⇒ 与全局探针同形，按 unknown 放行
	}
	ttl := evalsKeyProbeTTL()
	if ttl <= 0 {
		return llmKeyProbeUnknown, 0
	}
	fp := llm.KeyFingerprint(cred.Key)

	evalsKeyProbeMu.Lock()
	cur := evalsKeyProbeCur
	evalsKeyProbeMu.Unlock()

	if cur.fp != fp || cur.status == "" {
		s.triggerEvalsKeyProbe(cred.Base, cred.Key, fp)
		return llmKeyProbeUnknown, 0
	}
	if time.Since(time.Unix(cur.checkedAt, 0)) >= ttl {
		s.triggerEvalsKeyProbe(cred.Base, cred.Key, fp) // stale-while-revalidate
	}
	return cur.status, cur.checkedAt
}

// triggerEvalsKeyProbe 异步探一次（同一指纹只允许一枪在途），复用 probeLLMKey 四态映射。
func (s *Server) triggerEvalsKeyProbe(base, key, fp string) {
	evalsKeyProbeMu.Lock()
	if evalsKeyProbeInflight == fp {
		evalsKeyProbeMu.Unlock()
		return
	}
	evalsKeyProbeInflight = fp
	gen := evalsKeyProbeGen
	evalsKeyProbeMu.Unlock()

	go func() {
		status := probeLLMKey(base, key) // 唯一探测实现，与 llm_key_probe 共用
		evalsKeyProbeMu.Lock()
		if gen == evalsKeyProbeGen {
			evalsKeyProbeCur = evalsKeyProbeEntry{fp: fp, status: status, checkedAt: time.Now().Unix()}
			if evalsKeyProbeInflight == fp {
				evalsKeyProbeInflight = ""
			}
		}
		evalsKeyProbeMu.Unlock()
	}()
}

// resetEvalsKeyProbe 测试/换库用：清空缓存与在途标记（生产零调用）。
func resetEvalsKeyProbe() {
	evalsKeyProbeMu.Lock()
	evalsKeyProbeCur = evalsKeyProbeEntry{}
	evalsKeyProbeInflight = ""
	evalsKeyProbeGen++
	evalsKeyProbeMu.Unlock()
}
