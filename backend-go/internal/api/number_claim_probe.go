// ============ number_claim_probe.go · 数字语义认领档 Key 健康观测（2026-12-16）============
//
// 方案《数字语义认领门禁与写法补丁治理》§4.4：认领层读 stage_models.initial_evals 档的 Key
// （qualityjudge.resolveStageKey("initial_evals")）。本探针让那把 Key 的健康度在 /api/health
// 可见——避免"健康面 ok 但认领层 401 静默降级成 P1"的假绿。
//
// 与 evals_key_probe 同构、共用 probeLLMKey 与三态词（ok/invalid/unknown）：
//   - ★ taskType 必须传非 "review"（judge_probe.go:29-35：review→review_evals，其它→initial_evals），
//     才能与认领层同一把 Key；传 "initial" 明确指向 initial_evals 档。
//   - 未独立配该档（继承全局）⇒ unknown 放行，与全局探针同形；
//   - 只出状态词与 checked_at，绝不出 base/model/Key。
//
// NUMBER_CLAIM_PROBE=0|off|false ⇒ handleHealth 不输出这两个字段（健康面回退）。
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

// numberClaimProbeEntry 一份 initial_evals 档探测缓存。fp 是当时探的那把 Key 的指纹。
type numberClaimProbeEntry struct {
	fp        string
	status    string
	checkedAt int64
}

// 认领档探针的进程级缓存状态：当前探测档、在途指纹、代次（reset 作废在途枪）。
var (
	numberClaimProbeMu       sync.Mutex
	numberClaimProbeCur      numberClaimProbeEntry
	numberClaimProbeInflight string
	numberClaimProbeGen      uint64
)

// numberClaimProbeEnabled 认领档 Key 观测开关（默认开）。
func numberClaimProbeEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NUMBER_CLAIM_PROBE"))) {
	case "0", "off", "false":
		return false
	}
	return true
}

// numberClaimProbeTTL 探测缓存有效期：env NUMBER_CLAIM_PROBE_TTL_SEC，默认 300s，钳 0–3600。
func numberClaimProbeTTL() time.Duration {
	v := strings.TrimSpace(os.Getenv("NUMBER_CLAIM_PROBE_TTL_SEC"))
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

// numberClaimProbeState 读 initial_evals 档探针状态（status, checkedAt Unix 秒）。
// ★ taskType="initial" ⇒ ResolveJudgeForProbe 走 initial_evals 分支，与认领层同源。
func (s *Server) numberClaimProbeState(ctx context.Context) (string, int64) {
	if s == nil || !numberClaimProbeEnabled() {
		return llmKeyProbeUnknown, 0
	}
	cred := evals.ResolveJudgeForProbe(s.Cfg, s.Store, "initial")
	if !cred.Configured || cred.Key == "" || strings.TrimSpace(cred.Base) == "" {
		return llmKeyProbeUnknown, 0 // 未独立配该档 ⇒ unknown 放行
	}
	ttl := numberClaimProbeTTL()
	if ttl <= 0 {
		return llmKeyProbeUnknown, 0
	}
	fp := llm.KeyFingerprint(cred.Key)

	numberClaimProbeMu.Lock()
	cur := numberClaimProbeCur
	numberClaimProbeMu.Unlock()

	if cur.fp != fp || cur.status == "" {
		s.triggerNumberClaimProbe(cred.Base, cred.Key, fp)
		return llmKeyProbeUnknown, 0
	}
	if time.Since(time.Unix(cur.checkedAt, 0)) >= ttl {
		s.triggerNumberClaimProbe(cred.Base, cred.Key, fp)
	}
	return cur.status, cur.checkedAt
}

// triggerNumberClaimProbe 异步探一次（同一指纹只允许一枪在途），复用 probeLLMKey 三态映射。
func (s *Server) triggerNumberClaimProbe(base, key, fp string) {
	numberClaimProbeMu.Lock()
	if numberClaimProbeInflight == fp {
		numberClaimProbeMu.Unlock()
		return
	}
	numberClaimProbeInflight = fp
	gen := numberClaimProbeGen
	numberClaimProbeMu.Unlock()

	go func() {
		status := probeLLMKey(base, key) // 唯一探测实现，与 llm_key_probe / evals 共用
		numberClaimProbeMu.Lock()
		if gen == numberClaimProbeGen {
			numberClaimProbeCur = numberClaimProbeEntry{fp: fp, status: status, checkedAt: time.Now().Unix()}
			if numberClaimProbeInflight == fp {
				numberClaimProbeInflight = ""
			}
		}
		numberClaimProbeMu.Unlock()
	}()
}

// resetNumberClaimProbe 测试/换库用：清空缓存与在途标记（生产零调用）。
func resetNumberClaimProbe() {
	numberClaimProbeMu.Lock()
	numberClaimProbeCur = numberClaimProbeEntry{}
	numberClaimProbeInflight = ""
	numberClaimProbeGen++
	numberClaimProbeMu.Unlock()
}
