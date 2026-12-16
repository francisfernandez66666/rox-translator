// ============ number_claim_resolver.go · 数字语义认领层的组合根（2026-12-16）============
//
// 方案《数字语义认领门禁与写法补丁治理_20261216.md》§2.1 的组合根：把
// qualityjudge.NumberClaimResolver 适配成 engine.NumberClaims（numberclaim.Resolver 接口），
// 不复制任何提示词/证据校验/取键逻辑——那些全在 qualityjudge 一处。
//
// 开关：NUM_SEMANTIC_CLAIM=0|off|false ⇒ 返回 nil，认领层逐字节关闭（规则层已收口，
// 缺失按 §2.4 降级 P1 警告）；NUM_CLAIM_MAX_PER_TICKET=0 同样视为关闭（不产生模型调用）。
// 依赖缺失（cfg/client/store 任一空）⇒ nil，fail-open 只警告不阻断。
// =============================================
package main

import (
	"os"
	"strconv"
	"strings"

	"translator/internal/config"
	"translator/internal/engine"
	"translator/internal/llm"
	"translator/internal/qualityjudge"
	"translator/internal/store"
)

// newNumberClaimResolver 构造认领适配器；不可用（关档/依赖缺失）返回 nil。
func newNumberClaimResolver(cfg *config.Config, eng *engine.Engine, st *store.Store) *qualityjudge.NumberClaimResolver {
	if cfg == nil || eng == nil || st == nil {
		return nil
	}
	if !qualityjudge.NumberClaimsEnabled() {
		return nil
	}
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("NUM_CLAIM_MAX_PER_TICKET"))); err == nil && v == 0 {
		return nil // 上限 0 = 显式关闭认领，不产生任何模型调用
	}
	client := eng.LLM
	if client == nil {
		client = llm.NewClient(cfg)
	}
	j := qualityjudge.New(cfg, client, st)
	if j == nil {
		return nil
	}
	return qualityjudge.NewNumberClaimResolver(j)
}
