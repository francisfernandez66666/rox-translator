// ============ translationqa/types.go · 职责说明 ============
// 文档级翻译质量门禁的数据结构与内嵌配置加载器。
//
// 这个文件只做两件事：
//  1. 定义 23 条断言的报告结构（谁命中、属于 TRANS 还是 SOURCE、级别、行号、动作）；
//  2. 把 output/<request_id>/artifacts/ 下已经定稿的六份开工产物用 go:embed 编进二进制，
//     避免运行时再依赖外部文件路径，也避免“代码一套口径、文档另一套口径”。
//
// 注意：本包是**文档级**门禁，和 internal/gate 的**段落级**硬闸并存。
// internal/gate 管每一段的非空、乱码、数字保持等；本包管整篇的行对齐、章节编号、
// 源文异常保真、品牌知识库核对等，两者不互相替代。
// =============================================
package translationqa

import (
	"embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed data/*.json
var dataFiles embed.FS

// Glossary 是翻译系统最终定稿的术语表。
type Glossary struct {
	Version   string          `json:"version"`   // 术语表版本，随代码一起发布
	Authority string          `json:"authority"` // 定稿权归属，固定为 translation_system
	Final     bool            `json:"final"`     // 是否允许运行时改译法，false 表示只读
	Note      string          `json:"note"`      // 口径说明，写进报告便于排障
	Entries   []GlossaryEntry `json:"entries"`   // 源词到唯一译法的映射
}

// GlossaryLangTarget 一个语种下的定稿译法（★ 工单150 A1：canonical 带语种维度）。
//
// Target 是该 (源词, 语种) 的唯一事实源；Aliases 只做放行匹配（命中即视为已遵循），
// 不进任何 Banned 集。allow_inflection / scope 沿用各自语种的匹配口径。
type GlossaryLangTarget struct {
	Target          string   `json:"target"`
	Aliases         []string `json:"aliases,omitempty"`
	AllowInflection bool     `json:"allow_inflection"`
	Scope           string   `json:"scope"`
}

// GlossaryEntry 一条术语定稿。
//
// ★ 工单150 A1：canonical 唯一事实源是 Targets[lang]（带语种维度）。
// 扁平字段 Target/AllowInflection/Scope/AllowedAbbreviation 仅保留 he 基线投影，
// 由 loadAll 从 Targets["he"] 派生，供尚未切到 TermFor(lang) 的旧读者逐字节兼容；
// 任何新代码不得再直接读扁平字段决定目标语译法，一律走 TermFor(lang)。
type GlossaryEntry struct {
	Source  string                        `json:"source"`  // 中文源词
	Targets map[string]GlossaryLangTarget `json:"targets"` // 各语种定稿（唯一事实源）

	// 以下为 he 基线投影，loadAll 派生；不写进 JSON。
	Target              string `json:"-"`
	AllowInflection     bool   `json:"-"`
	Scope               string `json:"-"`
	AllowedAbbreviation string `json:"-"`
}

// TermFor 返回该源词在 lang 下的规范译法与别名；该语种没有行 ⇒ ok=false（no-op）。
// ★ 不写 default、不回退 en、不借用 he：某语种没数据必须显式表现为"没数据"，
// 否则"没数据"会被静默当成"有数据"，第二把尺子当场长出来（方案 §8.4）。
func (g GlossaryEntry) TermFor(lang string) (target string, aliases []string, ok bool) {
	t, found := g.Targets[lang]
	if !found || strings.TrimSpace(t.Target) == "" {
		return "", nil, false
	}
	return t.Target, append([]string(nil), t.Aliases...), true
}

// BrandKnowledge 是品牌与产品专名的知识库快照；它替代了静态白名单。
type BrandKnowledge struct {
	Version           string       `json:"version"`            // 知识库版本
	SourceOfTruth     string       `json:"source_of_truth"`    // 唯一真源名称
	WhitelistRequired bool         `json:"whitelist_required"` // 固定 false：不设白名单
	Note              string       `json:"note"`
	Entries           []BrandEntry `json:"entries"`
}

// BrandEntry 一个品牌或产品专名。
type BrandEntry struct {
	Name        string `json:"name"`                   // 源文写法，如 ROX LEAD-AI
	Canonical   string `json:"canonical"`              // 知识库规定写法
	Lang        string `json:"lang,omitempty"`         // ★ J1：语言码（空=语言无关基线，对全部目标语生效）
	SourceLine  int    `json:"source_line"`            // 原文出现行号，便于回归定位
	He3Observed string `json:"he3_observed,omitempty"` // he-3 基线中的实际写法
	Note        string `json:"note,omitempty"`
}

// SourceRegistry 是源文异常登记表，SRC-01 的机器可读基线。
type SourceRegistry struct {
	Version    string          `json:"version"`
	Policy     string          `json:"policy"`
	Owner      string          `json:"owner"`
	GateClass  string          `json:"gate_class"`
	GateAction string          `json:"gate_action"`
	Entries    []SourceAnomaly `json:"entries"`
}

// SourceAnomaly 一个已登记的源文/导出异常。
type SourceAnomaly struct {
	ID             string `json:"id"`              // 登记表编号，如 SA-04
	Line           any    `json:"line"`            // 行号或 global/chapter-6（只作日志/点名，不作判据）
	SourcePattern  string `json:"source_pattern"`  // 源文形态
	ExpectedTarget string `json:"expected_target"` // 译文必须保留的语义形态说明
	He3Observed    string `json:"he3_observed,omitempty"`
	Status         string `json:"status"` // preserved 或 VIOLATION
	Assertion      string `json:"assertion,omitempty"`
	Severity       string `json:"severity,omitempty"`
	// ★ 2026-12-10 方案 D1：动态判据的机器可读形态。line 只用于点名，
	// 真正判命中只看 MatchKind + SourcePattern，位置变化不影响判据。
	MatchKind string `json:"match_kind,omitempty"`
}

// RegressionCases 是 he-3 基线与 he-6 反例的回归标注。
type RegressionCases struct {
	Version          string           `json:"version"`
	Baseline         string           `json:"baseline"`
	AdversarialSet   string           `json:"adversarial_set"`
	BaselinePositive []RegressionCase `json:"baseline_positive_cases"`
	BaselineManual   []RegressionCase `json:"baseline_manual_cases"`
	BaselineNegative []RegressionCase `json:"baseline_negative_cases"`
	Adversarial      []RegressionCase `json:"adversarial_cases"`
}

// RegressionCase 一条回归用例。
type RegressionCase struct {
	Line      int    `json:"line"`
	Assertion string `json:"assertion"`
	Expected  string `json:"expected"`
	Defect    string `json:"defect,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// RepairDict 是译后自动修复字典：只做唯一正确解替换。
type RepairDict struct {
	Version   string       `json:"version"`
	Authority string       `json:"authority"`
	Note      string       `json:"note"`
	Rules     []RepairRule `json:"rules"`
}

// RepairRule 一条修复规则。mode=auto 才允许自动替换，context 只标记交人工。
type RepairRule struct {
	Source string   `json:"source"`
	Wrong  []string `json:"wrong"`
	Right  string   `json:"right"`
	Mode   string   `json:"mode"`
	Guard  string   `json:"guard"`
	Lang   string   `json:"lang,omitempty"` // ★ 工单150 A1.1：空＝he；其它语种按码匹配
}

// GateConfig 是门禁阈值与运行口径的定稿件。
type GateConfig struct {
	Version        string               `json:"version"`
	Baseline       string               `json:"baseline"`
	AdversarialSet string               `json:"adversarial_set"`
	AssertionCount int                  `json:"assertion_count"`
	Thresholds     Thresholds           `json:"thresholds"`
	GateStates     map[string]GateState `json:"gate_states"`
	Runtime        RuntimeConfig        `json:"runtime"`
}

// Thresholds 是七项判据口径中的机器可读部分。
type Thresholds struct {
	STR01LineDiff             string     `json:"STR-01_line_diff"`
	Term02Scope               string     `json:"TERM-02_scope"`
	Term05CoverageDenominator string     `json:"TERM-05_coverage_denominator"`
	FID03RatioDenominator     string     `json:"FID-03_ratio_denominator"`
	FID04LengthRatio          FID04Range `json:"FID-04_length_ratio"`
}

// FID04Range 是长度比抽检区间。
type FID04Range struct {
	Calibration string    `json:"calibration"`
	Interval    []float64 `json:"interval"`
	Severity    string    `json:"severity"`
	Note        string    `json:"note"`
}

// GateState 一种门禁状态。
type GateState struct {
	ExitCode  int    `json:"exit_code"`
	Condition string `json:"condition"`
}

// RuntimeConfig 是门禁运行细节。
type RuntimeConfig struct {
	SourceClassEffect   string `json:"source_class_effect"`
	AlignmentFailure    string `json:"alignment_failure"`
	ManualItemOwner     string `json:"manual_item_owner"`
	ManualItemSLAHours  int    `json:"manual_item_sla_hours"`
	ManualItemTimeout   string `json:"manual_item_timeout"`
	RetryLimitPerBlock  int    `json:"retry_limit_per_block"`
	RetryExceededAction string `json:"retry_exceeded_action"`
	SourceIssuesPolicy  string `json:"source_issues_policy"`
}

// Hit 是一条断言命中记录。
type Hit struct {
	ID       string `json:"id"`       // 断言编号，如 SRC-01
	Class    string `json:"class"`    // TRANS 或 SOURCE
	Line     int    `json:"line"`     // 行号；0 表示整篇
	Severity string `json:"severity"` // P0 或 P1
	Detail   string `json:"detail"`   // 人读说明
	Action   string `json:"action"`   // 修复动作
	// Subject 是整篇命中的可定位主体（TERM-03 为源文品牌名）。
	// 只给救援腿用来把 Line=0 的整篇断言映射到具体源行；不改文案、级别与判据。
	Subject string `json:"subject,omitempty"`
}

// SourceIssue 是一条归档到 source_issues.json 的源文问题。
type SourceIssue struct {
	ID       string `json:"id"`   // 登记表编号
	Line     string `json:"line"` // 行号或范围描述
	Pattern  string `json:"pattern"`
	Owner    string `json:"owner"`
	Severity string `json:"severity,omitempty"`
}

// JobManifest 是门禁与翻译流水线之间传递状态的任务清单。
// 失败时必须能定位到具体源段落，而不是整篇重跑。
type JobManifest struct {
	SourceAnomalyRegistry string   `json:"source_anomaly_registry"` // 源文异常登记表版本
	GlossaryVersion       string   `json:"glossary_version"`        // 术语表版本
	NormalizationVersion  string   `json:"normalization_version"`   // 归一化规则版本
	BlockID               string   `json:"block_id,omitempty"`      // 出错块编号，整篇门禁可为空
	RetryCount            int      `json:"retry_count"`             // 当前块已重试次数
	AssertionResults      []string `json:"assertion_results"`       // 命中断言编号列表
}

// Counts 是报告计数。
type Counts struct {
	P0Trans      int `json:"P0_TRANS"`     // 翻译侧阻断数
	P1Trans      int `json:"P1_TRANS"`     // 翻译侧警告数
	SourceNotes  int `json:"SOURCE_NOTES"` // 源文备注数，不影响状态
	Undetermined int `json:"UNDETERMINED"` // 无法判定数，终态 BLOCK
}

// Report 是文档级门禁的完整报告。
type Report struct {
	State          string        `json:"state"`     // PASS / WARN / BLOCK
	ExitCode       int           `json:"exit_code"` // 0 / 1 / 2
	Baseline       string        `json:"baseline"`  // 本次基线版本
	Version        string        `json:"version"`   // 门禁配置版本
	AssertionTotal int           `json:"assertion_total"`
	Counts         Counts        `json:"counts"`
	Hits           []Hit         `json:"hits"`
	SourceIssues   []SourceIssue `json:"source_issues"`
	Undetermined   []string      `json:"undetermined"`
	Manifest       *JobManifest  `json:"manifest,omitempty"`
}

// 六份产物的缓存：embed 数据只读，解析一次即可，避免每段翻译重复解析 JSON。
var (
	loadOnce     sync.Once
	glossaryData Glossary
	brandData    BrandKnowledge
	registryData SourceRegistry
	casesData    RegressionCases
	configData   GateConfig
	repairData   RepairDict
	loadErr      error
)

// loadAll 从 embed 文件系统解析全部开工产物。
func loadAll() error {
	loadOnce.Do(func() {
		for name, dst := range map[string]any{
			"data/glossary.json":                &glossaryData,
			"data/brand_knowledge.json":         &brandData,
			"data/source_anomaly_registry.json": &registryData,
			"data/regression_cases.json":        &casesData,
			"data/gate_config.json":             &configData,
			"data/repair_dict.json":             &repairData,
		} {
			raw, err := dataFiles.ReadFile(name)
			if err != nil {
				loadErr = err
				return
			}
			if err := json.Unmarshal(raw, dst); err != nil {
				loadErr = err
				return
			}
		}
		// ★ 工单150 A1：把 targets["he"] 投影回扁平字段，供尚未切到 TermFor 的旧读者
		// （TERM-05 覆盖率、repair_dict 约束句）逐字节保持改造前行为。唯一事实源仍是 Targets。
		for i := range glossaryData.Entries {
			e := &glossaryData.Entries[i]
			if h, ok := e.Targets["he"]; ok {
				e.Target = h.Target
				e.AllowInflection = h.AllowInflection
				e.Scope = h.Scope
				if len(h.Aliases) > 0 {
					e.AllowedAbbreviation = h.Aliases[0]
				}
			}
		}
	})
	return loadErr
}

// Config 返回门禁配置副本，供调用方读取阈值而不得修改内部状态。
func Config() GateConfig {
	_ = loadAll()
	return configData
}

// GlossarySnapshot 返回术语表副本。
func GlossarySnapshot() Glossary {
	_ = loadAll()
	return glossaryData
}

// BrandSnapshot 返回品牌知识库副本。
func BrandSnapshot() BrandKnowledge {
	_ = loadAll()
	return brandData
}

// RegressionSnapshot 返回回归用例副本，供自动化测试读取。
func RegressionSnapshot() RegressionCases {
	_ = loadAll()
	return casesData
}
