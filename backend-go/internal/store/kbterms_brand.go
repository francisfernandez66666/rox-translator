// ============ kbterms_brand.go · 职责说明 ============
// 品牌专名专用的 KB 查询（2026-12-09 工单 T20261209095528FK5 批）。
//
// 与 FindTermsBySubstring 的差别只有两点：
//  1. 传**全文**而不是前 8 行/200 字——旧采样会让文档后段的品牌（Coze/Dify 在第 264 段）
//     即便登记在 KB 也取不到；
//  2. 缓存键用全文 sha256 而不是把超长文本直接拼进 key，避免大文档把进程内缓存撑爆。
//
// 查询方向与可见域过滤完全沿用 FindTermsBySubstring：
// `? LIKE '%' || e.source_text || '%'`，即「传入文本里出现了哪些 KB 源词」。
// 单独放新文件是 AGENTS §一·1 的 store 冻结规则（kbpackages.go 只减不增）。
// ============================================
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"translator/internal/db"
)

// FindBrandTermsForTexts 查询本次全文里出现的 module=brand 术语（layer=1）。
// tenant/org 的可见域口径与 FindTermsBySubstring 逐字一致；结果按源文长度降序。
func (s *Store) FindBrandTermsForTexts(tid, orgID int64, texts []string) ([]*KBEntry, error) {
	if s == nil || s.db == nil || len(texts) == 0 {
		return nil, nil
	}
	full := strings.Join(texts, "\n")
	if strings.TrimSpace(full) == "" {
		return nil, nil
	}
	sum := sha256.Sum256([]byte(full))
	key := "brand|" + strconv.FormatInt(tid, 10) + "|" + strconv.FormatInt(orgID, 10) + "|" + hex.EncodeToString(sum[:])
	if v, ok := termCache.Load(key); ok {
		if cv := v.(*termCacheVal); time.Since(cv.at) < termCacheTTL {
			return cv.data, nil
		}
		termCache.Delete(key)
	}
	q := "SELECT e.id, e.tenant_id, e.package_id, e.layer, e.source_lang, e.source_text, e.target_lang, e.target_text, e.module, e.created_at, e.updated_at " +
		"FROM kb_entries e JOIN kb_packages p ON e.package_id=p.id " +
		"WHERE e.tenant_id=? AND e.source_lang=? AND e.layer=1 AND e.module='brand' " +
		"AND p.role='source' AND COALESCE(p.enabled,1)=1 " +
		"AND ? LIKE '%' || e.source_text || '%' " +
		"AND (" +
		"  p.org_id = 0" +
		"  OR p.pack_type IN ('industry','locale')" +
		"  OR p.org_id = ?" +
		"  OR (p.org_id <> 0 AND p.org_id <> ? AND COALESCE(p.share_cross_dept,1)=1)" +
		") " +
		"ORDER BY length(e.source_text) DESC, CASE p.pack_type WHEN 'tenant' THEN 0 WHEN 'industry' THEN 1 ELSE 2 END, e.layer, e.id"
	rows, err := db.Query(s.db, db.CurrentDialect(), q, tid, "zh", full, orgID, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*KBEntry
	for rows.Next() {
		var e KBEntry
		if err := rows.Scan(&e.ID, &e.TenantID, &e.PackageID, &e.Layer, &e.SourceLang,
			&e.SourceText, &e.TargetLang, &e.TargetText, &e.Module, &e.CreatedAt, &e.UpdatedAt); err != nil {
			continue
		}
		out = append(out, &e)
	}
	termCache.Store(key, &termCacheVal{at: time.Now(), data: out})
	return out, nil
}
