// ============ 本文件职责中文说明 ============
// 2026-12-04「全量译出与复核腿存活」批 D6／R1：复核腿三档运营配置的
// **字段名与合法区间**唯一前端出处。
//
// 三档（都是平台级、对所有租户每一单生效）：
//   · fail_streak（review_fail_streak）：复核模型连续几轮零产出即进冷却；
//   · backoff_sec（review_backoff_sec）：冷却窗口秒数（窗口内一次都不拨，到期自己再试）；
//   · batch_max（review_batch_max）：批量复核单批段数上限（批次太大 ⇒ 模型吃不完 ⇒ 整批零产出）。
//
// 为什么单独一个纯模块（而不是放在 src/api/billing.ts 里）：管理台各面板的测试夹具
// 都按枚举 mock @/api 的表面；常量一旦也从那个 barrel 走，每加一档就要同时改 N 份 mock——
// 漏一处的表现不是报错，而是整块表单渲染崩（同 textLineTiers.ts 的理由）。
//
// ★ 区间/缺省不是前端自己拍的：必须与后端 api/review_config.go 的 reviewCfgFields
//   以及读侧钳位（engine.reviewFailStreak／reviewBackoff／reviewBatchMax）逐字相等；
//   等值由 src/lib/reviewTiers.crossSide.lock.test.ts 机械钉住（改一侧必红）。
// ★ 这一族**没有 0 档语义**：0 一旦同时表示"立刻重试"与"永不再试"，两种语义必然打架；
//   关熔断的唯一出口是独立开关 REVIEW_BACKOFF_OFF=1（env，改后需重启）。
// ============================================

/** 三档的请求体字段名（顺序即表单展示顺序，也是"三项必须一次交齐"的判据来源） */
export const REVIEW_TIER_FIELDS = [
  "fail_streak",
  "backoff_sec",
  "batch_max",
] as const;

/** ReviewTierField：档位字段名的联合类型，与 REVIEW_TIER_FIELDS 逐键同源 */
export type ReviewTierField = (typeof REVIEW_TIER_FIELDS)[number];

/** 字段名 → system_config 键名（界面要回显"库里存的那一份"，两侧必须同源于这一处映射） */
export const REVIEW_TIER_CONFIG_KEYS: Record<ReviewTierField, string> = {
  fail_streak: "review_fail_streak",
  backoff_sec: "review_backoff_sec",
  batch_max: "review_batch_max",
};

/** 合法区间（含端点）。与后端 reviewCfgFields 逐字相等——见文件头那条跨侧锁 */
export const REVIEW_TIER_RANGES: Record<ReviewTierField, [number, number]> = {
  fail_streak: [1, 10],
  backoff_sec: [1, 3600],
  batch_max: [5, 20],
};

/** 代码缺省档（与后端 reviewCfgFields.def 同值；界面提示与夹具共用，避免各处手写数字） */
export const REVIEW_TIER_DEFAULTS: Record<ReviewTierField, number> = {
  fail_streak: 3,
  backoff_sec: 300,
  batch_max: 15,
};
