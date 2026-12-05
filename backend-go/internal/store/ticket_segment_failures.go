// ============ ticket_segment_failures.go · 职责说明 ============
// store 包「工单逐段未译出记账」窄域文件（★ 2026-12-04 A2，方案《修改方案_全量译出与复核腿存活_20261204.md》§4-A）。
//
// 为什么需要这张表：现网工单被拒时只能看到一句「文档门禁阻断 STR-04@55」，运维既不知道
// 这一单还有多少段没译出、也不知道各段的成因（是上游断了、还是短格长度爆炸、还是枚举序号丢失）。
// 三类读数此前全部散在日志里，而日志里同一条失败会被重复打 18 行（现网实证），
// 真正的第一因反而被淹掉。⇒ 把「哪一段、哪一语种、为什么、第几次」落成结构化行：
//
//	① B 包救援账本的持久化形态（attempts 累加）；
//	② 工单详情「哪些段没译出、为什么」的数据源；
//	③ 复核腿空槽清单的来源（不再靠"猜哪些是空的"）。
//
// 三条硬口径（改这块前必读）：
//   - **src_text 是客户资料，只进库、永不进日志**（AGENTS §19 族一的隐私口径）；
//   - **唯一键是 (ticket_id, lang, src_hash)**，同一段重复失败只累加 attempts，不插新行——
//     否则一份大文档重试三轮就能把表撑出三倍体积，而「这段试了几次」反而读不出来；
//   - **每单行数上限 5000**（SegmentFailurePerTicketCap）：超出只累加已有行、不再插新行，
//     防止超长文档把表撑爆（此时工单本身已严重异常，读侧仍能看到前 5000 段的成因）。
//
// 迁移：`CREATE TABLE IF NOT EXISTS` 走 db.ExecDDL（AGENTS §一·4 迁移唯一入口；
// 方言改写由 db.ToDialect 负责 AUTOINCREMENT→BIGSERIAL），**禁止**写一次性 ALTER。
// 方言：只写 INSERT/UPDATE/SELECT，不带尾随 LIMIT（AGENTS §一·4），SQLite 与 PG 同一条 SQL
// （UPSERT 用 ON CONFLICT，SQLite ≥3.24 与 PG 都认）。
// ============================================================
package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"translator/internal/db"
)

// SegmentFailurePerTicketCap 单个工单在 ticket_segment_failures 里的行数上限。
// 取 5000 的理由：一份 271 段的文档即使每段在 4 条链路上各失败一次，也远不到这个数；
// 真撞上它说明工单本身已异常（例如上游长时间不可用），此时继续插行只会让表膨胀而读不出更多信息。
const SegmentFailurePerTicketCap = 5000

// SegmentFailure 一段未译出的记账行（与表列一一对应）。
type SegmentFailure struct {
	ID        int64  `json:"id"`
	TicketID  int64  `json:"ticket_id"`
	Lang      string `json:"lang"`
	FragIndex int    `json:"frag_index"` // 过滤后片段下标（与 STR-04 的 @N 同源）
	SrcHash   string `json:"src_hash"`   // sha256(源文)，与 B 的账本同键
	SrcText   string `json:"-"`          // 客户资料：只进库、永不进日志/接口
	Reason    string `json:"reason"`     // A1 子原因码 / 救援腿原因码
	Stage     string `json:"stage"`      // initial / review / rescue / ctx_retry
	Attempts  int    `json:"attempts"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// SegmentSrcHash 段账本的统一键：sha256(源文) 的十六进制串。
// ★ 只有这一处实现：A2 的落库键与 B 的进程内账本必须同键，两处各算一遍哈希
// 迟早因为「有没有 TrimSpace」这类细节分叉，症状是"库里记了 3 次、账本还在放行"。
func SegmentSrcHash(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:])
}

// TicketSegmentFailuresMigrate 幂等建表（老库启动自动补；新库直接建）。
func (s *Store) TicketSegmentFailuresMigrate() error {
	const ddl = `CREATE TABLE IF NOT EXISTS ticket_segment_failures (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		ticket_id   INTEGER NOT NULL,
		lang        TEXT    NOT NULL,
		frag_index  INTEGER NOT NULL,
		src_hash    TEXT    NOT NULL,
		src_text    TEXT    NOT NULL,
		reason      TEXT    NOT NULL,
		stage       TEXT    NOT NULL,
		attempts    INTEGER NOT NULL DEFAULT 1,
		created_at  TEXT    NOT NULL,
		updated_at  TEXT    NOT NULL,
		UNIQUE(ticket_id, lang, src_hash)
	)`
	return db.ExecDDL(s.db, db.CurrentDialect(), ddl)
}

// RecordSegmentFailure 记一次段失败，返回（累计尝试次数, 是否该键的首次失败, 错误）。
//
// 返回值里的 first 供 A3 使用：**只有首次失败才打 WARN**，之后的失败只累加计数——
// 现网 18 行同一条日志把真正的第一因淹了，这个布尔就是那件事的判据。
//
// 语义细节：
//   - 已存在的键：attempts+1，并刷新 reason/stage/updated_at（最后一次成因更有诊断价值）；
//   - 新键且该单已达上限：不插行，返回 (0,false,nil) —— 调用方据此不重复打日志；
//   - 新键且未达上限：插一行 attempts=1，返回 (1,true,nil)。
func (s *Store) RecordSegmentFailure(rec SegmentFailure) (attempts int, first bool, err error) {
	if rec.TicketID <= 0 {
		return 0, false, errors.New("ticket_id 必须为正数")
	}
	if rec.Lang == "" || rec.SrcHash == "" || rec.Reason == "" || rec.Stage == "" {
		return 0, false, errors.New("lang/src_hash/reason/stage 均不能为空")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	d := db.CurrentDialect()

	var prev int
	serr := db.QueryRow(s.db, d,
		`SELECT attempts FROM ticket_segment_failures WHERE ticket_id=? AND lang=? AND src_hash=?`,
		rec.TicketID, rec.Lang, rec.SrcHash).Scan(&prev)
	switch {
	case serr == nil:
		// 已存在：累加并刷新成因。不做 attempt 上限（次数本身就是要读的事实）。
		if _, uerr := db.Exec(s.db, d,
			`UPDATE ticket_segment_failures
			 SET attempts=attempts+1, reason=?, stage=?, frag_index=?, updated_at=?
			 WHERE ticket_id=? AND lang=? AND src_hash=?`,
			rec.Reason, rec.Stage, rec.FragIndex, now,
			rec.TicketID, rec.Lang, rec.SrcHash); uerr != nil {
			return prev, false, uerr
		}
		return prev + 1, false, nil
	case !errors.Is(serr, sql.ErrNoRows):
		return 0, false, serr
	}

	// 新键：先数该单已有行数，撞上限就不插（不报错——这是设计内的降级，不是失败）。
	var n int
	if cerr := db.QueryRow(s.db, d,
		`SELECT COUNT(1) FROM ticket_segment_failures WHERE ticket_id=?`, rec.TicketID).Scan(&n); cerr != nil {
		return 0, false, cerr
	}
	if n >= SegmentFailurePerTicketCap {
		return 0, false, nil
	}
	if _, ierr := db.Exec(s.db, d,
		`INSERT INTO ticket_segment_failures
		 (ticket_id, lang, frag_index, src_hash, src_text, reason, stage, attempts, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		rec.TicketID, rec.Lang, rec.FragIndex, rec.SrcHash, rec.SrcText, rec.Reason, rec.Stage, now, now); ierr != nil {
		// 并发下两个 goroutine 同时判"不存在"时，后插的那一个会撞唯一键——
		// 这不是错误，退化成一次累加即可（否则并发救援腿会把失败当成异常上报）。
		if db.IsUniqueViolation(ierr) {
			if _, uerr := db.Exec(s.db, d,
				`UPDATE ticket_segment_failures
				 SET attempts=attempts+1, reason=?, stage=?, updated_at=?
				 WHERE ticket_id=? AND lang=? AND src_hash=?`,
				rec.Reason, rec.Stage, now, rec.TicketID, rec.Lang, rec.SrcHash); uerr != nil {
				return 0, false, uerr
			}
			return prev + 1, false, nil
		}
		return 0, false, ierr
	}
	return 1, true, nil
}

// ListSegmentFailures 读某工单的全部段失败行（按语种、片段下标排序，便于工单详情展示）。
// 上限与建表上限同源：调用方拿到的是"能记账的那些段"，超出部分在入库时已被拒。
func (s *Store) ListSegmentFailures(ticketID int64) ([]SegmentFailure, error) {
	rows, err := db.Query(s.db, db.CurrentDialect(),
		`SELECT id, ticket_id, lang, frag_index, src_hash, src_text, reason, stage, attempts, created_at, updated_at
		 FROM ticket_segment_failures WHERE ticket_id=? ORDER BY lang, frag_index`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SegmentFailure
	for rows.Next() {
		var r SegmentFailure
		if err := rows.Scan(&r.ID, &r.TicketID, &r.Lang, &r.FragIndex, &r.SrcHash, &r.SrcText,
			&r.Reason, &r.Stage, &r.Attempts, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// （唯一冲突判定一律走 internal/db.IsUniqueViolation：AGENTS §一·3 通用能力下沉，
// 本地不得再抄一份文案匹配——db 包的 conflict_dialect_gate_test.go 会红灯。）
