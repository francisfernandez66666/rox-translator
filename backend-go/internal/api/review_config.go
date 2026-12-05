// ============ 本文件职责中文说明 ============
// 2026-12-04「全量译出与复核腿存活」批 R1：复核腿三档运营配置口。
//
// 接口（仅平台超管，形制照 text_line_config.go，不新造页面、不开第二套 KV 编辑面）：
//   - GET  /api/admin/config/review  回显三档的**生效值**（现读读侧钳位函数）＋库内原值＋代码缺省＋区间
//   - POST /api/admin/config/review  保存 {"fail_streak":3,"backoff_sec":600,"batch_max":8} 或 {"reset":true}
//
// 为什么回显必须现读读侧：钳位是判据的一部分。库里存 0 而读侧按 1 用，
// 管理台若原样回显 0，运营看到的是"我配了 0"，值班按 0 推行为——读数撒谎比没有读数更坏
// （同 text_line_config.go 那条理由）。
//
// ★ 这一族**没有 0 档语义**：`backoff_sec` 的 0 一旦同时表示"立刻重试"与"永不再试"，
// 两种语义必然打架；关熔断的唯一出口是独立开关 `REVIEW_BACKOFF_OFF=1`（env，改后需重启）。
// ⇒ 写入侧一律拒 0 与越界值，**库里一字不动**（不留半套参数：三项一次交齐）。
//
// ★ 三项的区间/缺省与读侧钳位必须逐字相等，由两道锁机械钉住：
//
//	backend-go/internal/api/review_config_gate_test.go（写侧拒收 + 读侧边界）
//	frontend-react/src/lib/reviewTiers.crossSide.lock.test.ts（跨侧等值）
//
// ==========================================
package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	apierrors "translator/internal/errors"
	"translator/internal/store"
)

// reviewCfgField 一条复核档位在管理台上的表述。
type reviewCfgField struct {
	jsonField string // 请求体里的字段名
	key       string // system_config 键名（小写键，与 engine 读点同源）
	def       int    // 代码缺省（与读侧同一个常量；本口只用于回显"缺省是多少"）
	lo, hi    int    // 允许区间（含端点）——读侧钳位同一区间
}

// reviewCfgFields 三项可配档位，顺序即表单展示顺序，也是"三项必须一次交齐"的判据来源。
// ⚠️ lo/hi 只是**写入侧的拒收区间**；读侧钳位在 engine 那三个函数里，
//
//	两侧等值由 review_config_gate_test.go 与前端跨侧锁逐条比字符串钉住（改一侧必红）。
var reviewCfgFields = []reviewCfgField{
	{"fail_streak", "review_fail_streak", 3, 1, 10},
	{"backoff_sec", "review_backoff_sec", 300, 1, 3600},
	{"batch_max", "review_batch_max", 15, 5, 20},
}

// handleAdminReviewConfig GET/POST /api/admin/config/review —— 复核腿档位超管口。
func (s *Server) handleAdminReviewConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleAdminReviewConfigGet(w, r)
	case http.MethodPost:
		s.handleAdminReviewConfigSave(w, r)
	default:
		s.writeError(w, r, apierrors.New(apierrors.ErrMethodNotAllowed, "方法不允许"))
	}
}

// reviewCfgEffective 现读三档的**生效值**（读侧钳位函数）＋库内原值＋代码缺省＋区间。
// GET 回显与 POST 保存后回显必须是同一个函数——否则"保存成功却回显旧值"只能靠人眼发现。
func (s *Server) reviewCfgEffective() map[string]interface{} {
	eff := map[string]interface{}{}
	stored := map[string]string{}
	ranges := map[string][2]int{}
	defs := map[string]int{}
	for _, f := range reviewCfgFields {
		raw := ""
		if s.Store != nil {
			raw, _ = s.Store.GetConfig(f.key)
		}
		stored[f.key] = raw
		eff[f.jsonField] = s.reviewCfgLiveValue(f)
		ranges[f.jsonField] = [2]int{f.lo, f.hi}
		defs[f.jsonField] = f.def
	}
	return map[string]interface{}{
		"success":  true,
		"tiers":    eff,    // 生效值（读侧钳位后真正在用的那一档）
		"stored":   stored, // 库内原值（与生效值不同就说明脏值被钳位）
		"defaults": defs,
		"ranges":   ranges,
	}
}

// reviewCfgLiveValue 按字段取读侧此刻真正生效的那一档。
// 走 engine 那三个薄导出口（唯一实现），不在本文件重算钳位。
func (s *Server) reviewCfgLiveValue(f reviewCfgField) int {
	if s.Engine == nil {
		return f.def // 引擎没装配（挂件/工具形态的实例）⇒ 按代码缺省回显，不猜库里脏值
	}
	switch f.key {
	case "review_fail_streak":
		return s.Engine.ReviewFailStreak()
	case "review_backoff_sec":
		return s.Engine.ReviewBackoffSec()
	case "review_batch_max":
		return s.Engine.ReviewBatchMax()
	}
	return f.def
}

// handleAdminReviewConfigGet 回显三档。鉴权与保存口同一档（平台级档位）。
func (s *Server) handleAdminReviewConfigGet(w http.ResponseWriter, r *http.Request) {
	if _, err := s.requireReviewCfgAdmin(w, r); err != nil {
		return
	}
	writeJSON(w, 200, s.reviewCfgEffective())
}

// handleAdminReviewConfigSave 校验先行、三项都过才整批落库（半套参数＝一条腿新档一条腿旧档）。
func (s *Server) handleAdminReviewConfigSave(w http.ResponseWriter, r *http.Request) {
	u, err := s.requireReviewCfgAdmin(w, r)
	if err != nil {
		return
	}
	// 指针字段：nil＝没提交这一项（与"提交了 0"必须可区分，否则脏值会被当成"清空"落库）。
	var req struct {
		FailStreak *int `json:"fail_streak"`
		BackoffSec *int `json:"backoff_sec"`
		BatchMax   *int `json:"batch_max"`
		Reset      bool `json:"reset"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
			`请求格式错误：需为 {"fail_streak":3,"backoff_sec":600,"batch_max":8}`))
		return
	}
	submitted := map[string]*int{
		"fail_streak": req.FailStreak, "backoff_sec": req.BackoffSec, "batch_max": req.BatchMax,
	}
	// —— 恢复缺省：写成空串，读侧遇空回代码缺省 ⇒ 与"从未配过"完全同形，
	//    不留 0 这种会被误读成"一枪都不打"的中间态。
	if req.Reset {
		for _, f := range reviewCfgFields {
			if err := s.Store.SetConfig(f.key, ""); err != nil {
				s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "恢复缺省失败："+err.Error()))
				return
			}
		}
		s.Store.LogAudit(s.effTenant(r, u), u.ID, "review_config_reset", "system_config",
			"复核腿三档已清空，回落代码缺省 fail_streak=3 backoff_sec=300 batch_max=15")
		writeJSON(w, 200, s.reviewCfgEffective())
		return
	}
	vals := map[string]int{}
	for _, f := range reviewCfgFields {
		p := submitted[f.jsonField]
		if p == nil {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
				"三项档位必须一次提交，缺少 "+f.jsonField))
			return
		}
		v := *p
		if v < f.lo || v > f.hi {
			s.writeError(w, r, apierrors.New(apierrors.ErrValidation,
				f.jsonField+" 必须落在 "+strconv.Itoa(f.lo)+" ~ "+strconv.Itoa(f.hi)+
					"（这一族没有 0 档语义：0 或负数＝立刻重试/永不重试两种含义打架，脏值不落库）"))
			return
		}
		vals[f.key] = v
	}
	// 全部校验通过后才落库：任一越界在上面就返回了，库里一个字都没动。
	for _, f := range reviewCfgFields {
		if err := s.Store.SetConfig(f.key, strconv.Itoa(vals[f.key])); err != nil {
			s.writeError(w, r, apierrors.New(apierrors.ErrInternal, "保存失败："+err.Error()))
			return
		}
	}
	s.Store.LogAudit(s.effTenant(r, u), u.ID, "review_config_save", "system_config",
		"复核腿档位已保存 fail_streak="+strconv.Itoa(vals["review_fail_streak"])+
			" backoff_sec="+strconv.Itoa(vals["review_backoff_sec"])+
			" batch_max="+strconv.Itoa(vals["review_batch_max"]))
	writeJSON(w, 200, s.reviewCfgEffective())
}

// requireReviewCfgAdmin 平台级档位鉴权：只走 requireAdminUser 这一道共享闸。
// 这三项改的是**所有租户每一单**的复核行为，给租户配等于"A 租户能把 B 租户的复核拖慢"，
// 方向与租户隔离相反（同 text_line_config.go 的口径）。
func (s *Server) requireReviewCfgAdmin(w http.ResponseWriter, r *http.Request) (*store.User, error) {
	u, err := s.requireAdminUser(r)
	if err != nil {
		s.writeAuthzError(w, r, err)
		return nil, err
	}
	return u, nil
}
