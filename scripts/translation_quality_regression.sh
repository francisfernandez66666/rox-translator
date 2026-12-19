#!/usr/bin/env bash
# ============ translation_quality_regression.sh · 职责说明 ============
# 翻译系统质量提升（2026-11-20 P0–P5）的**定向回归脚本**：把当天新增/改造的
# 全部测试聚合成一条命令，供改翻译链代码后快速自证，不必跑全量 go test（分钟级、且全量会
# 撑大沙盒 profile）。全部通过时末行输出 TRANS_QUALITY_REGRESSION_ALL_OK=1。
#
# 覆盖范围（对应方案《施工方案_翻译系统语言污染与结构保真_20261120.md》§11）：
#   P0 骨架判据     — textscript/target_consistency + engine/translation_guard_lang
#   P1 Markdown保真 — fileproc/md_marker_conserve + md_structure(Md/RoundTrip)
#   P2 字符污染     — gate/script_consistency + engine/foreign_script_strip
#   P3 高频词/复核  — engine/highfreq + gate/term_consistency + engine/delivery_notes(物理行号)
#   P5 门禁         — gateguard 登记 + engine/file_fidelity 指纹
#
# 用法：bash scripts/translation_quality_regression.sh
# 环境：只方言钉 sqlite，避免 UAT 的 PG env 泄漏进内存 SQLite 单测。
# ============================================
set -uo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$HERE/.." && pwd)"
cd "$REPO_ROOT/backend-go" || exit 1

PASS=0
FAILN=0
# 本脚本的临时判读日志用 mktemp 生成并在退出时清理，避免 /tmp 残留测试数据。
TV_COMPARE_LOG="$(mktemp "${TMPDIR:-/tmp}/tv_compare_selftest.XXXXXX")"
trap 'rm -f "$TV_COMPARE_LOG"' EXIT
run() {
  local label="$1"; shift
  echo "--- $label ---"
  # 反空转：捕获完整输出后再判。go test 对「-run 模式命中 0 个测试」仍返回 0 且
  # 只打 testing: warning: no tests to run —— 那是假绿（本批 TestFileWritePoints 真踩过）。
  # 这里命中该警告即判失败，杜绝「脚本全绿但守卫从没跑过」。
  local out
  out=$(env DB_DRIVER=sqlite DB_DSN= go test -count=1 "$@" 2>&1)
  local rc=$?
  printf '%s\n' "$out" | tail -5
  if [ "$rc" -ne 0 ] || printf '%s' "$out" | grep -q 'no tests to run'; then
    echo "FAIL:${label}（非零退出或 -run 命中 0 测试）"
    FAILN=$((FAILN+1))
  else
    PASS=$((PASS+1))
  fi
}

# P0 判据层
run "P0:骨架判据(textscript)" ./internal/textscript/ -run 'TestTargetConsistency|TestLangToScript'
run "P0:骨架判据(engine)"    ./internal/engine/ -run 'TestIsSkeletonForLang|TestCJKEcho'

# P1 结构层
run "P1:Markdown标记守恒"    ./internal/fileproc/ -run 'TestMdMarkerConserve|TestMdRestoreMarkers|TestMdRealDocRoundTrip|TestMdInlineMarkers|TestMdLinkUrlProtected|TestMdTableCellColumnsConserved'
run "P1:结构指纹"            ./internal/engine/ -run 'Fidelity'

# P2 脚本层
run "P2:脚本一致性(gate)"    ./internal/gate/ -run 'TestScriptConsistency|TestTargetChars|TestRunWithTerms|TestRunNoFalsePositive'
run "P2:外来脚本清洗"        ./internal/engine/ -run 'TestStripForeignScripts|TestPostProcessTranslationNoFalseStrip|TestPostProcess|PostProcess'

# P3 高频词/复核层
run "P3:高频词抽取"          ./internal/engine/ -run 'TestHighfreq|TestStripCodeFence'
run "P3:术语一致性(gate)"    ./internal/gate/ -run 'TestCheckTermConsistency|TestTermRequirementAliases'
# ★ 2026-11-20 修正：原 -run 模式 TestFileWritePoints 命中 0 个函数（真实名为
#   TestFileTranslationWritePointsAllGuarded / TestFileWritePointScannerDetectsUnguardedWrite），
#   该腿此前是「假绿」——写点守卫没被回归脚本真正跑到。改为两个真实名，杜绝空转。
run "P3:写点/未译清单"       ./internal/engine/ -run 'TestApplySegmentGates|TestDeliveryNotes|TestUntranslatedPhysicalLineMap|TestFileTranslationWritePointsAllGuarded|TestFileWritePointScannerDetectsUnguardedWrite'

# P5 门禁登记
run "P5:gateguard登记"       ./internal/gateguard/

# ============================================================================
# ★ 2026-11-22 今日开发内容（真值 tv8–tv10 暴露的缺陷 + 全量红灯收口），
#   按「新增一条锁就进回归脚本」的纪律逐条登记，防止只跑全量时漏掉定向自证。
# 7 处译文缺陷的四类根因（提交 c922ccb2/13328fbe）
run "11-22:数字尾巴/量级口径" ./internal/engine/ -run 'TestDeliveryTailGarbage|TestMagnitudeInstruction|TestQuantity'
run "11-22:标题编号骨架"      ./internal/fileproc/ -run 'TestHeadingNumberBlock|TestMdHeadingNumber'
run "11-22:外来组合符/泰国"   ./internal/engine/ -run 'TestForeignScript|TestStripForeignScriptsInNonTarget'
# 数字换算判据与上下文重译（提交 1452092b/a6af7581）
run "11-22:数字期望判据"      ./internal/gate/ -run 'TestNumberExpectations|TestNumberExpectationsAgreeWithJudge|TestScriptConsistencyNeutralCell'
run "11-22:上下文重译分档"    ./internal/engine/ -run 'TestFileCtxRetryTargetsTierOrder|TestFileCtxRetryNumberExpectationsInPrompt|TestFileCtxRetryMissingSegmentGetsNumberExpectations|TestFileCtxRetryCandidatesOrderAndLimit'
run "11-22:救援段复核evals"   ./internal/engine/ -run 'TestRescueReviewEvalDegradesQuietly|TestReviewScope'
# ★ 2026-11-22 诊断日志：救援段被拒原因名必须与采纳布尔同源（单一判据）
run "11-22:被拒诊断同源"      ./internal/engine/ -run 'TestRejectReason'
# ★ 2026-11-22 tv12：数量表达豁免（正确纯数字译文不被骨架/回显误杀，错量级仍拒）
run "11-22:数量交付豁免"      ./internal/engine/ -run 'TestQuantityDelivery|TestRejectReasonNamesSkeleton'
# 全量 -race 四处红灯修复（提交 d4edb4bf）：SQL 方言包装 + D3 字面量门禁 + 守卫反证
run "11-22:SQL方言包装守卫"   ./internal/db/ -run 'TestNoRawSQLOutsideDialectWrapper|TestRawSQLPatternHasTeeth|TestNoRawUniqueViolationLiteralOutsideHelper|TestUniqueViolationLiteralScanHasTeeth|TestNoUncoveredDialectConstructs|TestDialectScanPatternsActuallyFire'
run "11-22:方言裸SQL修复回归" ./internal/store/ -run 'TestOutboundNoAntiPatterns'
# ★ 2026-11-22 tv13 终轮：静默垃圾格、金额格确定性换算、标注节按行去重
run "11-22:金额格确定性交付" ./internal/engine/ -run 'TestDeterministicNumericDelivery|TestNumericCellShortLetterGarbage|TestDeliveryTranslationsNoShortLetterGarbage'
run "11-22:标注节按行去重" ./internal/engine/ -run 'TestUntranslatedNotesKeepEverySegment|TestUntranslatedNotesHeaderCountsUniqueLines|TestUntranslatedNotesNoMapKeepsSegments'
run "11-22:工单时限放宽" ./internal/service/ -run 'TestJobExecTimeout|TestMediaTimeoutForFiles|TestLongTaskBudgetsRaised'
run "11-22:多Key均衡调用" ./internal/engine/ -run 'TestPickPrimaryRotatesKeysInSamePool|TestPickPrimaryDoesNotMixDifferentPools|TestRouteQuotaFieldsOptional'
run "11-23:交付数字守恒" ./internal/engine/ -run 'TestVerifyDeliveredNumbers'
run "11-23:相邻加粗骨架" ./internal/fileproc/ -run 'TestRestoreAdjacentBoldSkeleton'

# ★ 2026-11-30 今日开发内容：文档级 23 条断言、三态门禁、译前术语注入与译后修复字典。
run "11-30:文档级门禁全部测试" ./internal/translationqa/
run "11-30:引擎文档门禁接线" ./internal/engine/ -run 'TestApplySegmentGates'

# ★ 2026-12-02 今日开发内容：标题「0901 副本」保真三处等值锁 + capWarnings 假绿加固。
#   上游补定稿术语与提示词约束，下游 SRC-01@1 改按行内容定位并分三档（近义降 P1、丢编号仍 P0）。
#   capWarnings 曾把末尾 P0「阻断」截掉 ⇒ docGateBlockMessage 假绿放行，现豁免文档门禁项。
run "12-02:标题副本三处等值锁" ./internal/translationqa/ -run 'TestTitleFidelityLayered|TestTermsForAndPromptConstraints|TestRepairTitleCopyVariants'
run "12-02:文档门禁告警不截断" ./internal/engine/ -run 'TestCapWarningsPreservesDocGate'
# 生产验证补腿（同日）：首翻提示词必须拿到定稿术语与保真约束，且译文记忆键要折进约束。
run "12-02:首翻保真接线" ./internal/engine/ -run 'TestPromptConstraintReachesBatchFirstPass|TestQATermsPrependedBeforeMaxTerms'
# ★ 2026-12-06：工单 T202612060807257R3 的「线索→לידה」驳回终因，字典必须能确定性修复且不越界。
run "12-06:线索误译修复" ./internal/translationqa/ -run 'TestRepairLeadsNotBirth'
run "12-06:复核腿定稿术语RAG" ./internal/engine/ -run 'TestReviewLegsCarryGlossaryRAG'

# ★ 2026-12-07：工单 T202612070001337KY 脏数据根因——写库判据与缓存失效。
#   写库只查可用性不查数字等价 ⇒ 差 10 倍译法入库反复命中；清库不失效 A 层 LRU ⇒ 清洗空转。
run "12-07:写库数字门禁" ./internal/engine/ -run 'TestTMWriteBackRejectsNumberMismatch|TestTMWriteBackRejectsNumberTamper|TestTMWriteBackAcceptsEquivalentNumber|TestTMWriteBackBothCallSitesGuarded|TestTMWriteBackGateUsesDocGateRuler'
run "12-07:缓存指纹失效" ./internal/engine/ -run 'TestTMEpochBumpClearsLRU|TestTMEpochScriptPathRespectsTTL|TestTMEpochUnchangedKeepsLRU|TestTMEpochFirstInitConcurrent|TestTMEpochReadFailKeepsLRU|TestTMNoTmOnceLeftBehind|TestTMPurgeScriptBumpsEpoch|TestNoRawTMDeleteOutsidePurge'
# 并发那条必须真跑 race，否则 data race 回归测不到：
run "12-07:缓存并发race" ./internal/engine/ -run 'TestTMEpochFirstInitConcurrent' -race
run "12-07:审计判据单尺" ./internal/translationqa/ -run 'TestNumberPairUsableMatchesDocGate|TestNumberPairUsableChildExemptions'
# ★ 2026-12-07 追加：复核批并发化 + 预算按待产出字符分档（工单 138 的复核腿吃掉 83 分钟）。
run "12-07:复核批并发与分档" ./internal/engine/ -run 'TestReviewBatchConcurrencyClamp|TestReviewBatchRunsChunksInParallel|TestReviewBudgetCeilingTiersByChars|TestReviewBatchStaggerKnob|TestReviewDialRetriesOnceOnRateLimit'

# ★ 2026-12-08：一次报全/定点重译/回退行 ack（工单 138→142 批）
run "12-08:文档门禁报全与ack" ./internal/engine/ ./internal/translationqa/ -run 'TestDocGateAllBlocks|TestApplySegmentGatesRescue|TestDocGateRescueTargets|TestDocGateRescueRounds|TestDocGateC3RollbackAck|TestRunDocumentAck'
# ★ 2026-12-08b：混合 P0 救援通用解法（独立账本 + 数值/专名提示词组合）
run "12-08b:DocP0独立救援账本" ./internal/engine/ -run 'TestDocGateRescueUsesOwnLedger|TestDocGateRescueBudgetBounded|TestDocGateRescueCallCapGlobal|TestDocGateCallCapSkipsInstant|TestDocGateRescueBudgetKillSwitch|TestDocGateRescueBudgetClamp|TestDocGateMixedP0NeverFallsBack|TestNumericP0StillVetoesFallback|TestDocGateSegmentLogUsesOwnDenominator'
run "12-08b:DocP0数值专名提示" ./internal/engine/ ./internal/translationqa/ -run 'TestDocGateRescueNumberHintsInjected|TestDocGateRescueTermHintsInjected|TestDocGateRescueMixedP0HintHasBoth|TestDocGateNonNumericHintUnchanged|TestFeedbackAndContextPromptSitesCarryTermNote|TestDocGateCandidateDecisionNamesReason|TestProperNounCanonicalsForSingleSource|TestProperNounCanonicalsForCoversAllTableEntries|TestNumberEquivalenceHintsForUsesSingleTable'
# ★ 2026-12-09：驳回单逐段真值 + 历史 TM 服从 FID-05 对照表 + 定点清库入口
run "12-09:驳回真值与TM专名对齐" ./internal/engine/ ./internal/service/ ./internal/translationqa/ -run 'TestDocGateBlockResultKeepsFinalSegments|TestTicketSegmentsPersistBeforeErrorEarlyReturn|TestTMProperNounGuardUsesSingleCanonicalTable|TestTMReadGuardDropsBadHitFromBothLayers|TestProperNounCanonicalsRejectHistoricalBadWording|TestTMPurgeScriptBumpsEpoch'
# ★ 2026-12-09：品牌专名同源（工单 T20261209095528FK5：Coze/Dify 被音译，TERM-03 整篇命中又不进救援）
run "12-10:品牌专名同源" ./internal/engine/ ./internal/translationqa/ -run 'TestBrandPolicyForCoversAllTableEntries|TestBrandVerbatimFlagFollowsCanonicalNotLanguage|TestBrandVerbatimUsableRejectsTransliteration|TestBrandPromptConstraintLanguageNeutral|TestBrandHintInjectedForAllLangs|TestHeOnlyConstraintBytesUnchanged|TestBrandConstraintReachesBatchFirstPass|TestBrandConstraintInTMContextHash|TestTenantBrandEntriesCoverLateSegments|TestDocGateRescueCarriesBrandHint|TestTerm03RescueTargetsGenerated|TestTerm03RescueAdoptionRejectsTransliteration|TestEngineAndGateShareOneBrandPolicy|TestBrandPresenceWarningFromSnapshot|TestTMWriteBackRejectsBrandTransliteration|TestTMWriteBackBrandGuardAllCallSites'

# ★ 2026-11-22 tv13：判读脚本「区间共享量级词」假红锁。
#   v1 把正确译文 `1.5–2.5 מיליון` 读成 [1.5, 2.5e6] ⇒ L160 假红；v3 修后
#   必须同时保证 65–120 מיליון / 300 מיליון+ 这类真量级错仍判红（反向对照在自锁里）。
if python3 "$REPO_ROOT/output/tv_acceptance_20261121/tv_compare_selftest.py" >"$TV_COMPARE_LOG" 2>&1; then
  PASS=$((PASS+1))
  printf '%s\n' "OK:11-22:判读脚本量级词假红锁"
else
  echo "FAIL:11-22:判读脚本量级词假红锁"
  tail -12 "$TV_COMPARE_LOG"
  FAILN=$((FAILN+1))
fi

# 前端文档级门禁提示块（2026-11-30 新增）
if (cd "$REPO_ROOT/frontend-react" && npx vitest run src/components/DocGateNoticeBlock.dom.test.tsx >"$TV_COMPARE_LOG" 2>&1); then
  PASS=$((PASS+1))
  printf '%s\n' "OK:11-30:文档门禁前端提示块"
else
  echo "FAIL:11-30:文档门禁前端提示块"
  tail -12 "$TV_COMPARE_LOG"
  FAILN=$((FAILN+1))
fi

# ★ 2026-12-04 全量译出与复核腿存活批（工单 T20261202163403KCP 复盘）：
#   按方案 §5 断言清单逐族登记。三条必跑腿（方案 §5 末段点名）：
#     ① 单标记回贴（T103 的确定性修法）；② 润色丢结构不采纳（C4 四处采纳点）；
#     ③ 批量复核流式（15 段可解析）。
run "12-04:枚举严格档+单源" ./internal/gate/ ./internal/translationqa/ -run 'TestEnumeration|TestCheckEnumerationKeepStrict|TestLeadingEnumeration'
run "12-04:文档门禁修复/回退" ./internal/engine/ -run 'TestRepairEnumerationLines|TestRepairThenDocumentGatePasses|TestApplySegmentGatesRepairsAndAccounts|TestApplySegmentGatesDocGateBlockForced|TestApplySegmentGatesRepairKillSwitch|TestDocGateBlockMessage'
run "12-04:润色丢结构不采纳" ./internal/engine/ -run 'TestReviewOutputKeepsStructure|TestReviewTranslationDropsStructureLosingPolish|TestReviewTranslationBatchDropsStructureLosingEntry|TestReviewBatchSafeKeepsMarker|TestReviewStructureGuardWiredAtFourAdoptionPoints'
run "12-04:复核预算/原因码/重拨" ./internal/engine/ -run 'TestReviewBudget|TestReviewFailureReasonOrder|TestReviewDial|TestReviewCooling|TestReviewTierOrder|TestReviewBatchMaxChunking'
run "12-04:复核流式/健康/熔断" ./internal/engine/ -run 'TestReviewStream|TestReviewHealth|TestReviewBreaker'
run "12-04:思考隔离与计费" ./internal/llm/ -run 'TestReasoning|TestEffectiveCompletion|TestStreamChat|TestCallChatBills|TestStreamAndCallChatCarrySameExtras'
run "12-04:复核档位接口" ./internal/api/ -run 'TestReviewCfg'
run "12-04:段失败落库/账本" ./internal/store/ ./internal/engine/ -run 'TestSegmentFailures|TestSegFail|TestSegRescue|TestSegmentFrag'
run "12-04:可用性与告警文案" ./internal/engine/ -run 'TestUsability|TestGateWarnings|TestIsTranslationUsable|TestNoIsTranslationUsable'

# 复核档位前端跨侧锁（字段/键/区间/缺省与后端等值）＋管理台渲染序。
if (cd "$REPO_ROOT/frontend-react" && npx vitest run src/lib/reviewTiers.crossSide.lock.test.ts src/components/admin/PlansP.review.dom.test.tsx >"$TV_COMPARE_LOG" 2>&1); then
  PASS=$((PASS+1))
  printf '%s\n' "OK:12-04:复核档位前端跨侧锁"
else
  echo "FAIL:12-04:复核档位前端跨侧锁"
  tail -12 "$TV_COMPARE_LOG"
  FAILN=$((FAILN+1))
fi

# ★ 2026-12-11 工单149「译文意见统一能力批」四条线（工单 T20261211094902GWD 复盘）：
#   A 数字契约贯穿全链（user 消息/逐段/复核 + 双向 NumberAudit + 确定性回填）；
#   B 章节编号去行首假设（RTL 编号后置不再误报 STR-03）；
#   C 降级态显式化 + 两套救援账本按有效调用记账；
#   D 展示层按根因聚合（不动 Report.Hits，救援目标不丢）。
run "12-11:A线数字契约与救援同源" ./internal/engine/ -run 'TestNumberContract|TestRescueAdoptionRejectsExtraNumber'
run "12-11:B线章节编号去排版依赖" ./internal/translationqa/ -run 'TestHeadingNumber|TestPureNumberNotHeading|TestSTR03NoFalsePositiveWhenNumberMoved'
run "12-11:C线降级态与账本保护" ./internal/engine/ -run 'TestEchoDoesNotConsumeLedger|TestRealFailureStillConsumes|TestDegradedGuardSwitchFallback|TestQualityTierCtx|TestQualityTierWiredAtAllEntries'
run "12-11:D线展示层根因聚合" ./internal/engine/ -run 'TestSameNumberThreeHitsCollapseToOne|TestIndependentP0NotCollapsed|TestDocRootCauseAggSwitchFallback|TestHitsNotRemovedByAggregation|TestCountsUnchangedAfterAggregation|TestAggregationDoesNotTouchReportHits'
run "12-11:D3历史P0回放集" ./internal/translationqa/ -run 'TestReplayCoversAllHistoricalIDs|TestReplayCasesActuallyFire'

# ============================================================================
# ★ 2026-12-13 工单150「术语约束全链通用闭环」（工单 T202612120350020O9 复盘）：
#   A 术语契约唯一出口 + 多语种结构 + 全量送达 + 硬约束不截断；
#   B 降级档保约束；C 救援采纳术语判据（不动全局可用性）+ 门禁 TERM-01 转救援目标；
#   D 形状锁/行为锁/跨面等值锁；E 429/404 自适应调速（AIMD）+ StatusError 域标签。
run "12-13:A线术语契约多结构与lang数据驱动" ./internal/translationqa/ -run 'TestGlossaryMultiLangShape|TestTermsForIsLangDataDriven|TestAliasFollowsSharedRuler'
run "12-13:A线全量载体与硬约束不截断" ./internal/engine/ -run 'TestTermContractSourceFullText|TestTermContractHardNotBudgeted|TestTermContractNoopWithoutData|TestTermContractWiredAtAllEntries'
run "12-13:C线救援采纳术语判据" ./internal/translationqa/ -run 'TestTermP0ViolationIsHardOnly'
run "12-13:D6跨面canonical等值锁" ./internal/translationqa/ -run 'TestCrossFaceCanonicalEquality'
run "12-13:E线StatusError域标签" ./internal/llm/ -run 'TestStatusErrorCarriesDomainFields|TestStatusErrorAuthStillWorks|TestParseRetryAfterShapes'
run "12-13:E线AIMD自适应调速" ./internal/adaptive/ -run 'TestAIMDMultiplicativeDecreaseAndAdditiveRecovery|TestAIMDRetryAfterWinsAndClamps|TestAIMDWaitRespectsContextDeadline|TestAIMDDomainsIndependent|TestAIMDDisabledIsNoop|TestParseEnvDuration'
run "12-13:E4复核腿自适应接线形状锁" ./internal/engine/ -run 'TestAdaptiveRateWired'
run "12-13:D5历史回放集含TERM/FID04" ./internal/translationqa/ -run 'TestReplayCoversAllHistoricalIDs|TestReplayCasesActuallyFire'

# ★ 2026-12-16 工单162「目标语脚本污染与重启串语闭环」A–E 五条腿：
#   A 统一 ScriptConsistent 判据（拉丁体系目标语不再整类放行）；
#   B 采纳链补脚本判据（堵住不过闸门的写入点）；
#   C FID-03 只计目标语体系字母（阿拉伯数字不进分母、源语言汉字归 FID-02）；
#   D 清洗链统一剥离外来字母簇；E 重跑三入口共用 HandleFile 的集成锁。
#   判据一律按书写体系（Script）组织，夹具不含工单/语种字面量常量。
run "12-16:A线脚本一致性统一判据" ./internal/gate/ -run 'TestScriptConsistent'
run "12-16:B线采纳链脚本判据" ./internal/engine/ -run 'TestFileScriptAdoptGuard'
run "12-16:C线FID03目标语口径" ./internal/translationqa/ -run 'TestFID03'
run "12-16:D线清洗链统一剥离" ./internal/engine/ -run 'TestStripForeignScripts|TestPostProcessTranslationNoFalseStrip'
run "12-16:E线重跑串语集成锁" ./internal/engine/ -run 'TestRerun'

# ★ 2026-12-16 数字语义认领门禁与「教门禁认写法」补丁治理：
#   规则层撤除 P1–P6 静态写法表（词表摘线/等价对删除/6月特化正则/行号特例）；
#   新增 numberclaim 认领接口 + qualityjudge 带证据回执的生产实现 + 组合根注入；
#   文档级 FID-01/FID-07/SRC-02a/SRC-01 与段级/写库/QA 接认领，判据不可用降级 P1 不阻断。
run "12-16:F线认领层缓存与证据校验" ./internal/numberclaim/ -run 'TestCacheKeyLangScoped|TestCacheRoundTrip|TestCacheCallLimitPerLang|TestCacheAcceptedForSource'
run "12-16:G线认领证据六条硬校验" ./internal/qualityjudge/ -run 'TestValidateClaimsSixRules|TestValidateClaimsSameEvidenceTwoValues|TestValidEvidence|TestValidReasonRejectsFormatPlaceholders|TestExtractJSONObject|TestClaimMeaningEvidenceGuardShape|TestSwitches'
run "12-16:H线文档门禁认领编排" ./internal/translationqa/ -run 'TestReconcileMissingAccepted|TestReconcileMissingUnavailableDegrades|TestReconcileUnavailableResolverDegrades|TestNumberPairUsableWithClaims|TestRunDocumentAckWithClaimsDowngradesP1|TestNumberEquivalenceHintsStaticTableRemoved|TestNumberPairUsableStructuralNormalization'
run "12-16:I线规则层写法补丁撤除" ./internal/gate/ -run 'TestNumberAuditLangLexiconDetached'
run "12-16:J线救援候选折行与拒收" ./internal/engine/ -run 'TestDocGateRescueCandidateFoldAndReject'
run "12-16:K线认领接线与降级档" ./internal/translationqa/ -run 'TestRunDocumentAckWithClaimsHitClearsFID01|TestClaimUnavailableStrictKeepsP0|TestFID07ClaimsThreeLegs|TestTitleFidelityClaimReceiptDecidesNear|TestTitleFidelityNoWordlistUsesClaims'
run "12-16:L线引擎认领接线" ./internal/engine/ -run 'TestNumberClaimHintsFromReceipt|TestNumericDeliveryClaimsExempts|TestRepairMissingNumberTokensClaims|TestDocGateCallSitesAllUseClaims'
run "12-16:M线QA认领减免" ./internal/qa/ -run 'TestQANumberClaimCutsError'
run "12-16:N线探针与健康面" ./internal/api/ -run 'TestNumberClaimProbeReadsInitialEvals|TestNumberClaimProbeDoesNotReadReviewEvals|TestHealthExportsNumberClaimProbeFields'
run "12-16:O线工作流认领接线" ./internal/orchestrator/ -run 'TestWorkflowClaimWiring'

# ★ 2026-12-17 工单 T202612162352393HJ（警告与未译根因治理）A–E 五腿：
#   A 认领降级原因可见（三处 Hit）/ B FID-03 适用域按可译内容占比 + 12-16 反证 /
#   C FID-04 文案带值（含 DEL-01 英文注入泄漏，同属文案面）/ D 附录成因前缀 /
#   E 上游拒因落账（请求级载体 + 源码接线锚点）。
run "12-17:A线认领降级原因可见" ./internal/translationqa/ -run 'TestDegradeReasonVisibleInHits|TestReconcileMissingUnavailableDegrades|TestRunDocumentAckWithClaimsDowngradesP1'
run "12-17:B线FID03适用域与反证" ./internal/translationqa/ -run 'TestFID03ApplicableByHanShare|TestFID03BrandCellsExemptChineseStillBlocked|TestFID03TargetScriptReport|TestFID03TargetScriptGuardOffRollback|TestFID03DigitsNeverInDenominator'
run "12-17:C线FID04带值与DEL01" ./internal/translationqa/ -run 'TestFID04DetailCarriesValues|TestDEL01EnglishGlossaryLeak'
run "12-17:D线未译成因前缀" ./internal/fileproc/ -run 'TestUntranslatedCausePrefix|TestUntranslatedNotesCounterIsReal'
run "12-17:E线拒因落账与接线" ./internal/engine/ -run 'TestUntranslatedCause|TestMergeDocGateNotes|TestFileTranslationWritePointsAllGuarded'

# ★ 2026-12-17 工单 T20261217153515EE8（驳回根因通用治理）A/A′/B1/B2 四腿：
#   A 采纳侧回显语料纳入 glossaryNote 骨架（R1–R4 + 反过杀）/ A′ internalLeakPhrases 锁死 8 条；
#   B1 源文碎片正则扩到任意粗体碎片两段形态（副本式 5.4 归档 SA-FRAG）；
#   B2 章节编号确定性回贴腿（含 `3\.6` 致命交叉锁）+ 接线/kill-switch + STR-03 正反向对照。
run "12-17:EE8-A骨架回显语料" ./internal/engine/ -run 'TestInstructionEchoGlossary|TestInstructionEchoOverreach|TestInstructionEchoRunLeg|TestInstructionEchoRunFloor'
run "12-17:EE8-A2清单锁与DEL01" ./internal/translationqa/ -run 'TestInternalLeakPhrasesFrozenList|TestDEL01EnglishGlossaryLeak'
run "12-17:EE8-B1碎片形态归档" ./internal/translationqa/ -run 'TestSourceFragment'
run "12-17:EE8-B2编号回贴腿" ./internal/engine/ -run 'TestRepairHeadingNumbers|TestApplySegmentGatesHeading'
run "12-17:EE8-B2编号断言对照" ./internal/translationqa/ -run 'TestHeadingNumber|TestSTR03|TestPureNumber'

# ★ 2026-12-18 工单 T202612180841352IA（id=168）三线：
#   C 事实句 cause 纳入质量类成因账（不再把质量拒收说成"上游限流"）；
#   A 整篇 TERM-03 按 ack 行过滤（未译段按原文保留不再二次判死）；
#   B DocP0 品牌候选跳过无关术语硬约束（主解除点）+ 混合目标仍求全 + BrandUsable 复核。
run "12-18:C线归因纳入质量账" ./internal/engine/ -run 'TestCoverageCause'
run "12-18:A线整篇TERM03-ACK" ./internal/translationqa/ -run 'TestTerm03Ack|TestBrandTermAcked'
run "12-18:B线品牌候选定向校验" ./internal/engine/ -run 'TestDocGateOnlyBrandP0|TestTerm03OnlyTargetNotKilled|TestMixedTermTargetStillRejected|TestBrandUsableStillGuards'

# ★ 2026-12-19 工单 T20261219173702E2N（译文保真与归因同源）A–D 六腿：
#   A 附录文案与 Cause 同源（含关档回退）/ B 批量数字标签别名与 STR-05 结构判据 /
#   C 高解析率块漏槽补一次整批重试 / D 话语开头 P1 观测（不阻断）。
run "12-19:A线附录文案同源" ./internal/engine/ -run 'TestUntranslatedReason|TestUntranslatedLastCauseWins|TestUntranslatedCauseWiringAnchors'
run "12-19:A线文案单一尺" ./internal/fileproc/ -run 'TestUntranslatedPhraseSingleRuler'
run "12-19:B线批量数字标签别名" ./internal/engine/ -run 'TestParseBatchOutputNumericAlias|TestStripNumericSlotTags|TestNumericSlotTagParity|TestStripNumericSlotTagsOnlyAtParseExit'
run "12-19:B线数字标签门禁" ./internal/translationqa/ -run 'TestSTR05NumericSlotTagLeak'
run "12-19:C线漏槽补拨" ./internal/engine/ -run 'TestBatchGapRetry'
run "12-19:D线话语前缀观测" ./internal/translationqa/ -run 'TestDiscoursePreface|TestConfigAndRegressionsLoaded'

echo "============================================================"
echo "PASS=$PASS FAIL=$FAILN"
if [ "$FAILN" -eq 0 ]; then
  echo "TRANS_QUALITY_REGRESSION_ALL_OK=1"
  exit 0
else
  echo "TRANS_QUALITY_REGRESSION_ALL_OK=0"
  exit 1
fi
