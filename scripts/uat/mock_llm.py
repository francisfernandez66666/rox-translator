#!/usr/bin/env python3
# -*- coding: utf-8 -*-
# ============================================================================
# scripts/uat/mock_llm.py — UAT 专用 mock LLM 服务
# 提供 OpenAI 兼容 /v1/chat/completions 与 /v1/embeddings：
#   - chat：按行保留行号前缀、内容换成**纯拉丁**假译文载荷（latin_payload：
#     `TranslatedEN item <8 个字母>`；源文本就全 ASCII 时原样透传）
#     ★ 后缀必须是**字母**（P0-10②，2026-12-13）：旧写法取 md5 十六进制前 8 位，
#     hex 自带 0-9 ⇒ 译文凭空多出源文没有的数字，撞 translationqa 的 SRC-02a（行级）＝
#     一整片 53 红里的第二条独立成因。后缀只影响"长得像不像一次翻译"，锁认的是前缀字面。
#     ★ 载荷里**不许嵌源文汉字**：引擎出栈链的 `PostProcessTranslation`（en 腿）本来就要剥掉
#     残留汉字，旧写法 `TranslatedEN(源文前 20 字)` 会被剥成 `TranslatedEN(，。)` 空壳，
#     再被 DEF-01 的指令回显判据判"不可用"⇒ 写入点不落键 ⇒ 文件链 0 产物（A16/T34/T39 红过两次，
#     第一次是标记契约、第二次是这里的载荷纯度）。前缀字面 `TranslatedEN` 保留：
#     A7/B2/B3/B8/T34/T47 那几条锁认的就是这个 token；
#     ★ 批量腿（engine.BatchTranslate）的 `<sN>…</sN>` 标记**逐字保留**、只换标记体内的正文，
#     否则 parseBatchOutput 解析出 0 条，文件链会"每段都没译出"（见下方 BATCH_MARK 注释）
#   - chat 的两个纯度触发器（UATPURITYREV / UATPURITYINIT，见下方★段）按「提示词是哪条腿」
#     定点回包，用来在真 HTTP 出口上复现㊶「审校腿把整句回译覆盖掉正确初翻」的现场
#   - embeddings：确定性伪向量（1024 维，L2 归一化），用于 KB 检索链路
# 用法：python3 mock_llm.py [port]   # 默认 8901
# ============================================================================
import json, re, hashlib, math, sys, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

NUM = re.compile(r'^(\s*)(\d+)([.、\)])\s*(.*)$')
# 批量腿的编号契约（engine.BatchTranslate 用 <sN>...</sN> 包裹每一条，见 engine.go 的 runChunk）。
# 桩必须**按同一条契约**回包：旧实现把整行塞进 TranslatedEN(...) 里，标记被吃掉 ⇒
# parseBatchOutput 解析出 0 条，文件链每一段都判"未译出"，产物 0 个文件而工单照回完成
# （A16/T34/T39 三条红的真身）。这是 §三 那条「假上游按我以为的契约实现＝给缺陷发证件」的又一形态：
# 桩错了不是产品错了，但桩错了会让**产品侧正确的降级链**看起来像缺陷。
BATCH_MARK = re.compile(r'^(\s*)<s(\d+)>(.*)</s\2>\s*$')
PRODUCT_FACT_MARK = '【产品事实】'

# ★ 2026-11-29 S1/S2/S3/S4 的定点判腿锚点（方案 §19.9 T98–T101）。
# 为什么按「提示词锚点 + 源文标记」分派而不是全局改写载荷：矩阵里几十条老锁认的是
# 通用 `TranslatedEN item <字母后缀>` 形态，任何全局变化都会把它们一起染红。
# 四条载荷各自只制造一条判据要观测的现场：
#   UATENUM   —— ①–⑥ 缺 ⑥、重复 ⑤（编号/枚举标记守恒）；
#   UATNUMDROP—— 纯拉丁无数字（结构观测「数字个数少于原文」）；
#   UATNUMEQ  —— 65–120 万 ≡ 650,000–1,200,000（数字单尺正腿）；
#   UATNUMNE  —— 右端改成 1,300,000（数字单尺反腿）。
JUDGE_MARK = '你是术语翻译审核员'
UAT_TRIGGER_PAYLOADS = (
    ('UATENUM', 'UATENUM-MISSING ①demand ②leads ③deal ④account ⑤funnel ⑤attribution'),
    ('UATNUMDROP', 'UATNUMDROP-DROPPED order amount total'),
    ('UATNUMEQ', 'Price 650,000–1,200,000'),
    ('UATNUMNE', 'Price 650,000–1,300,000'),
)

# ---------------------------------------------------------------------------
# ★ 2026-12-04 复核腿存活批（T104–T107）的定点触发器
#
# 与 UAT_TRIGGER_PAYLOADS 同一纪律：按「提示词锚点 + 源文标记」分派，只影响命中那一条请求，
# 通用 `TranslatedEN item <md8>` 形态一字不动（矩阵里几十条老锁认的就是它）。
#   UATREVKEEP —— 初翻保留 `④`，审校腿故意丢掉 `④`。C4 结构闸（reviewOutputKeepsStructure）
#                 必须拒掉这份审校稿、交付物保留 `④`；若结构闸失守，`④` 会从成品里消失。
#   UATREASON  —— 两条腿都回正常正文；审校腿另走 SSE 思考帧（见 do_POST / _send_sse），
#                 思考串绝不许出现在交付物里（D1 隔离），但字符数必须进 /metrics（D1 观测）。
#   UATBUDGET  —— 仅审校腿，**每次拨号**都回 finish=length + 空正文 + completion≈95% 预算，
#                 于是 reviewDial 的 2× 加宽重拨也拿不到正文，最终原因码必为 budget_exhausted。
# ---------------------------------------------------------------------------
REVKEEP = 'UATREVKEEP'
REVREASON = 'UATREASON'
REVBUDGET = 'UATBUDGET'
#   UATDOCGATE —— 文档门禁（he）的定点夹具：源段带 `④`，桩回的希伯来语**故意不带 `④`**
#                 且**一个数字都不带**（带数字会先撞 SRC-02a「译文多出原文没有的数字」，
#                 那样 T103 测到的就不是枚举回贴这条腿了）。修复腿必须把 `④` 回贴到行首。
DOCGATE = 'UATDOCGATE'
DOCGATE_HE = 'הפצה של לידים'
# 思考链正文：**刻意带一个可 grep 的字面**，交付物里出现即 T105 判红。
REASONING_TEXT = 'REASONING-SHOULD-NOT-APPEAR '

# 拨号/批量段数统计（T106/T107 的观测面）。ThreadingHTTPServer 会并发处理请求，
# 计数器必须加锁；只记聚合读数，不记源文/译文（与 mock 一贯的"不回抄客户资料"同口径）。
_STATS_LOCK = threading.Lock()
_STATS = {'dials': {}, 'batches': []}


def _stat_dial(key):
    with _STATS_LOCK:
        _STATS['dials'][key] = _STATS['dials'].get(key, 0) + 1


def _stat_batch(n):
    with _STATS_LOCK:
        _STATS['batches'].append(n)


def _stats_snapshot():
    with _STATS_LOCK:
        return {'dials': dict(_STATS['dials']), 'batches': list(_STATS['batches'])}


def _stats_reset():
    with _STATS_LOCK:
        _STATS['dials'] = {}
        _STATS['batches'] = []

# ---------------------------------------------------------------------------
# ★ 2026-12-14 T108/T109（方案 §L2 / §L3）· `GET /v1/models` 的可控桩
#
# 为什么需要它：`llm_key_probe`（F1/F2）是**按 Key 指纹缓存**的健康读数，
# 现网唯一能证明它的地方就是"上游那一个端点回什么"。UAT 里 Key 固定为 env `mock-key`，
# 改库不生效（llmsource 的 env>db 口径）⇒ 要翻探针档位只能让**上游端点**换脸。
#   ok        ⇒ 200（探针应得 `ok`）
#   401/403   ⇒ 探针应得 `invalid`
#   429/500/404 ⇒ 探针应得 `unreachable`（★ 映射边界：只有 401/403 才是 `invalid`）
#   timeout   ⇒ 不回包、睡过探针的 10s 客户端超时 ⇒ `unreachable`
#   drop      ⇒ 直接断连（模拟网关半开）⇒ `unreachable`
# 控制面只有本进程的 `/uat/models-mode` 一条（GET 读 / POST 设 / DELETE 复位），
# 刻意不落任何文件：它是测试夹具的即时状态，不是配置。
# ---------------------------------------------------------------------------
_MODELS_MODES = ('ok', '401', '403', '429', '500', '404', 'timeout', 'drop')
_MODELS_LOCK = threading.Lock()
_MODELS_MODE = {'m': 'ok'}


def _models_mode():
    with _MODELS_LOCK:
        return _MODELS_MODE['m']


def _set_models_mode(mode):
    mode = (mode or '').strip().lower()
    if mode not in _MODELS_MODES:
        return False
    with _MODELS_LOCK:
        _MODELS_MODE['m'] = mode
    return True


# ---------------------------------------------------------------------------
# ★ 0AR 第 8 波（㊶）· 译文脚本纯度触发器（UAT T70 段的耗材，别的段一个都不碰）
#
# 为什么要按「提示词是哪条腿」分派，而不是像 UATPSEUDO 那样只看源文：
#   ㊶ 的两条腿在真引擎里是**两个不同的出口**——
#     ② 审校腿产物脚本不纯 ⇒ 整份丢弃、保留初翻（engine.ReviewTranslation 返 ""）；
#     ④ 初翻腿尾段回译     ⇒ 只剥尾段（PostProcessTranslation → stripTrailingForeignResidual）。
#   源文里同一个标记会同时出现在初翻/审校/重翻三种提示词里，若不分腿，
#   「审校腿把初翻覆盖掉」这一档在矩阵里根本复现不出来（三条腿回同一份文本＝没有覆盖发生）。
#   ⇒ 用提示词自身的锚点串判腿：审校＝「资深翻译审校」（单段与批量共用），
#     带反馈重翻＝「前一次翻译被」，其余＝初翻。
#
# 两个触发器各自要制造的现场（正文标记刻意不同名，判据才能分清"谁出的栈"）：
#   UATPURITYREV  初翻回干净的中文（含 UAT-INIT-KEPT）；审校腿回"中文＋整句英文回译"
#                 （含 UAT-REV-BODY 与尾巴）。修法在 ⇒ 出栈是 UAT-INIT-KEPT 且无尾巴；
#                 把 ② 摘掉 ⇒ 出栈变 UAT-REV-BODY＋尾巴（两条判据同时红，这才是有判别力的锁）。
#   UATPURITYINIT 初翻腿自己就在尾段拼一句回译（含 UAT-INIT-TAIL）；审校腿回**空**
#                 （＝"这一轮不用改"，初翻是唯一的出栈来源）。这样 ④ 被摘掉时尾巴一定留在
#                 出栈里——若让审校腿回一份干净的中文，它会替 ④ 把尾巴掩盖掉，那条锁就是空转。
#   尾巴刻意**不带数字**：④ 的第三道前置是"数字序列逐字不变"，尾段带数字会被判"可能在传信息"
#   而原样保留，那是正确的保守行为，但不是本段要观测的形态。
#   带反馈重翻那一腿（正常流程里够不到）也照"保留审校现场"的口径回，
#   免得将来闸门判据一变，本段在 ② 被摘掉的情况下反而被重翻腿洗绿。
# ---------------------------------------------------------------------------
REVIEW_MARK = '资深翻译审校'
FEEDBACK_MARK = '前一次翻译被'
PURITY_REV = 'UATPURITYREV'
PURITY_INIT = 'UATPURITYINIT'
# 尾段回译：16 个连续拉丁词（㊶ 现网三条读数是 13／10／10 词，阈值 8 词两侧都留了余量）
PURITY_TAIL_EN = ('The following English sentence is a back translation '
                  'appended after the Chinese result by the upstream model')
PURITY_INIT_ZH = 'UAT-INIT-KEPT 本句为初翻保留版本，审校腿不该覆盖它。'
PURITY_REV_ZH = 'UAT-REV-BODY 审校腿改写后的正文，尾巴是模型自己补的回译。'
PURITY_TAIL_INIT_ZH = 'UAT-INIT-TAIL 初翻正文，尾段是它自己拼上去的回译。'


def prompt_kind(prompt):
    """按提示词锚点串判「这条回复是哪条腿要的」（㊶ 分腿判据的唯一依据）。
    参数 prompt 上游收到的最后一条 message 内容。返回 'review' / 'feedback' / 'initial'。"""
    if REVIEW_MARK in prompt:
        return 'review'
    if FEEDBACK_MARK in prompt:
        return 'feedback'
    return 'initial'


def purity_response(kind, prompt):
    """㊶ 触发器命中时的定点回包；不命中返回 None（走通用 TranslatedEN 形态）。
    参数 kind prompt_kind() 的判腿结果；prompt 原始提示词文本。"""
    if PURITY_REV in prompt:
        # 初翻腿＝干净中文；审校腿与重翻腿＝"中文＋整句回译"的不纯形态
        if kind == 'initial':
            return PURITY_INIT_ZH
        return PURITY_REV_ZH + ' ' + PURITY_TAIL_EN
    if PURITY_INIT in prompt:
        # 审校腿回空＝"这一轮没改"，出栈只能来自初翻 ⇒ ④ 是唯一能剥尾段的腿
        if kind == 'review':
            return ''
        return PURITY_TAIL_INIT_ZH + ' ' + PURITY_TAIL_EN
    return None


def latin_payload(src):
    """把源文折成一条**纯拉丁**的假译文载荷（为什么不回抄原文：见函数内注释）。

    ★ 这一条是 A16/T34/T39 三条文件链红的真身，也是 §三「假上游按我以为的契约实现＝给缺陷发证件」
      的第二个形态（第一个是不保留 <sN> 标记）：旧载荷写的是 `TranslatedEN(源文前 20 字)`，
      而引擎的出栈链里 `PostProcessTranslation` 的 en 腿**本来就要把残留汉字清洗掉**
      ——于是真译文变成 `TranslatedEN(，。)` 这样一个空壳，接着被 DEF-01 的指令回显判据
      (`isProseInstructionEcho`) 判"不可用"⇒ 写入点不落键 ⇒ 该语言一个产物都没有，
      完成话术却照写「文件翻译完成」（0 个文件）。
      ⇒ 桩必须回**目标语脚本**的正文，才不会替产品制造一个它自己治不了的形态。
      前缀字面 "TranslatedEN" 保留：A7/B2/B3/B8/T34/T47 那几条锁认的就是这个 token。
    · 源文里没有任何非 ASCII 字母时**原样透传**：那是产品的正确交付形态
      （translation_guard.go 判据 3′——纯代码/编号/符号段原样回吐不记「未译出」），
      桩在这里硬造一句拉丁话，反而会让那些段被判成"改写掉了"。
    """
    t = (src or '').strip()
    if t and all(ord(c) < 128 for c in t):
        return t
    # ★ P0-10②（2026-12-13）：后缀只取**字母**，不取十六进制——
    #   hexdigest 前 8 位里平均有 ~3 个数字，译文于是"新增了源文没有的数字"，
    #   translationqa 的 SRC-02a 行级判据（gate.go 的数字单尺）会把它判成结构不守恒，
    #   一整片 UAT 于是红在**桩的数字**而不是产品缺陷上。映射仍是确定性的
    #   （同一源文 → 同一后缀，矩阵里的等值锁照旧可复现）。
    digest = hashlib.md5(t.encode('utf-8')).hexdigest()
    suffix = ''.join('abcdefghijklmnop'[int(c, 16)] for c in digest[:8])
    return 'TranslatedEN item ' + suffix


def han_payload(src):
    """汉字系目标语（zh/zh_hant/ja/ko）沿用的**改造前逐字形态**：`TranslatedEN(源文前 20 字)`。
    为什么留一份而不是全站换成拉丁载荷：这些目标语的译文**本来就该带汉字**，
    桩给纯拉丁等于替产品造一个"审校腿脚本不纯"的现场——T70-c 那条交叉负向
    （无触发器的正常请求不许动纯度计数）就是这么被顶红的（run7 实测 delta=2）。
    非汉字符目标语走 latin_payload，两边各按**目标语自己的脚本**回包。"""
    t = (src or '').strip()
    return f'TranslatedEN({t[:20]})'


# 目标语脚本判据：提示词里的目标语名（中文界面用中文名、英文界面用英文名，两族都认）。
#   判据来源＝engine.translateInstructionCore 的两条分支（「翻译为简体中文」/「into Simplified Chinese」），
#   与 §一·12 那条「桩的形态来源必须从产品侧抄、不按字段名直觉拼」同一口径。
CJK_TARGET_MARKS = ('简体中文', '繁体中文', '日语', '韩语',
                    'Simplified Chinese', 'Traditional Chinese', 'Japanese', 'Korean')


def pick_payload(prompt_all):
    """按**目标语脚本**选载荷形态（whole-request 判一次，不逐行判）。
    参数 prompt_all 本轮全部 message 内容拼成的文本（含 system 指令，目标语名只在那里）。"""
    return han_payload if any(m in prompt_all for m in CJK_TARGET_MARKS) else latin_payload


def product_fact_response(prompt_all):
    """产品页提示词带公开事实时，桩按该事实回一句可被出站守卫核验的话。"""
    if PRODUCT_FACT_MARK not in prompt_all:
        return None
    tail = prompt_all.split(PRODUCT_FACT_MARK, 1)[1]
    for line in tail.splitlines():
        m = re.match(r'^- \[[^\]]+\]\s*(.+)$', line.strip())
        if m:
            return '该产品的公开信息：' + m.group(1).strip()
    return None


def judge_response(prompt_all):
    """S4 打分腿（qualityjudge.JudgeSystemPrompt 锚点）的两维 JSON 回包。

    默认高分 95/95 ⇒ 抽检通过；提示词里出现 UATSEMLOW（源段带它）⇒ 10/10 ⇒ 标记不通过。
    ⚠️ 必须先于 fake_translate 判：否则评分回包会被折成拉丁译文，ParseJudgeScores 无效
    ⇒ 整条抽检降级成"不可用"，T101 两条腿都读不到自己要的读数。
    """
    if JUDGE_MARK not in prompt_all:
        return None
    score = 10 if 'UATSEMLOW' in prompt_all else 95
    return json.dumps({'term': score, 'semantic': score}, ensure_ascii=False)


def uat_pin(line):
    """命中 T98–T100 验收标记时返回定点载荷；未命中返回 None（走通用载荷）。"""
    for mark, payload in UAT_TRIGGER_PAYLOADS:
        if mark in line:
            return payload
    return None


def rev_response(kind, text):
    """T104/T105 复核腿触发器：命中即**整串**回包（不逐行套载荷）。

    为什么整串：这两档要观测的是「初翻与审校是两份不同的稿」，
    逐行载荷会把审校腿也折成同一份 md5 形态，C4 结构闸就没有可判的差异。
    """
    if REVKEEP in text:
        if kind == 'review':
            # 审校稿丢掉 `④`：C4 必须拒掉它，交付物保留初翻那一份。
            return 'UATREV-BODY Distribution of leads'
        return 'UATREV-KEPT ④ Distribution of leads'
    if REVREASON in text:
        if kind == 'review':
            return 'UATREASON-REV reviewed body kept'
        return 'UATREASON-INIT initial body kept'
    return None


def docgate_payload(body):
    """T103 文档门禁夹具：命中 UATDOCGATE 时回一条**不带 `④`、不带数字**的希伯来语正文。

    为什么必须整串定点回包、且刻意丢掉 `④`：T103 要观测的正是「模型译得可用、但把枚举序号弄丢了」
    这条现网形态（工单 T20261202163403KCP 的真实成因）。用通用 `TranslatedEN item <字母后缀>` 载荷
    会带一串与源文无关的字母（P0-10② 已把后缀从十六进制改成纯字母，不会再凭空多出数字撞 SRC-02a），
    但仍不是"恰好丢 ④"这一份形态，所以这里仍整串定点回包。
    """
    return DOCGATE_HE if DOCGATE in body else None


def _pinned_line(body):
    """按 T98–T103 的定点触发器取回包；返回 (payload, 是否命中)。

    两处触发器的射程必须**一起**算进 pinned_hits：只数 uat_pin 会让 T103
    （docgate）在审校腿上被当成"零命中 ⇒ 没改"，那一单就永久测不到文档门禁。"""
    p = uat_pin(body)
    if p is not None:
        return p, True
    p = docgate_payload(body)
    return p, p is not None


def fake_translate(text, prompt_all=''):
    kind = prompt_kind(text)
    pinned = purity_response(kind, text)
    if pinned is not None:
        return pinned
    # ★ 载荷形态按目标语脚本分派（判据只看提示词，不看源文——源文脚本与目标语无关）
    payload = pick_payload(prompt_all)
    out = []
    # ★ P0-10①（2026-12-13）：记「本轮真的命中过定点触发器」的次数。
    #   审校腿的提示词里本来就带着待审原文，旧实现把它**当源文**逐行套 payload()，
    #   于是回执是一份"新造的译文"而不是"这一轮没改"——A16 出「源译行数 2/8」
    #   （文档门禁判「源译行数不守恒」），而真身是桩把审校请求当成了翻译请求。
    #   ⇒ 审校腿零命中 ⇒ 回空串（＝这一轮没改，初翻保留；调用计数仍照记）。
    #   ⚠️ 不能在本函数首行短路：逐行定点触发器（uat_pin／docgate_payload）必须先有机会命中，
    #      首行短路会把 T98–T103 那批"模型必须回这一份"的腿一起变成"没改"。
    pinned_hits = 0
    for line in text.split('\n'):
        b = BATCH_MARK.match(line)
        if b:
            # 批量腿：标记必须原样保留，只换标记体内的正文（契约见上方 BATCH_MARK 注释）
            body = b.group(3)
            pinned, hit = _pinned_line(body)
            if hit:
                pinned_hits += 1
            inner = (pinned if pinned is not None else
                     ('<target>UAT-PSEUDO-CLEANSSED></target>' if 'UATPSEUDO' in body
                      else payload(body)))
            out.append(f'{b.group(1)}<s{b.group(2)}>{inner}</s{b.group(2)}>')
            continue
        m = NUM.match(line)
        if m:
            pinned, hit = _pinned_line(m.group(4))
            if hit:
                pinned_hits += 1
            if pinned is not None:
                # 编号前缀属于源文件骨架，必须逐字保留（否则结构观测会先红在别的维上）
                out.append(f"{m.group(1)}{m.group(2)}{m.group(3)} {pinned}")
                continue
            if 'UATPSEUDO' in m.group(4):
                # UAT T48 触发器：模拟模型在无上下文短串上回显指令词元的「走形伪标签」形态
                # （实测交付 PDF 里的 `<target>#></target>`），必须被 stripPseudoTags 拆掉
                # 且保留标签体正文——若清洗链回退，T48 断言会立即抓到现场残留。
                out.append(f"{m.group(1)}{m.group(2)}{m.group(3)} <target>UAT-PSEUDO-CLEANSSED></target>")
            else:
                out.append(f"{m.group(1)}{m.group(2)}{m.group(3)} {payload(m.group(4))}")
        elif line.strip():
            pinned, hit = _pinned_line(line)
            if hit:
                pinned_hits += 1
            if pinned is not None:
                out.append(pinned)
            elif 'UATPSEUDO' in line:
                out.append("<target>UAT-PSEUDO-CLEANSSED></target>")
            else:
                out.append(payload(line))
        else:
            out.append(line)
    if kind == 'review' and pinned_hits == 0:
        # 审校腿没命中任何定点触发器 ⇒ 回"这一轮没改"（空串），不把提示词原文回吐成译文。
        return ''
    return '\n'.join(out)

class H(BaseHTTPRequestHandler):
    def log_message(self, *a): pass

    def _send(self, obj, code=200):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    # ★ 2026-12-04 T106/T107 的观测面：GET /uat/stats 出聚合读数，DELETE /uat/stats 清零。
    #   刻意只暴露计数（拨号次数、批量段数），不含源文/译文/提示词——
    #   mock 的日志本来就静默，这里也不该成为客户资料的第二个落点。
    def do_GET(self):
        if self.path.endswith('/uat/stats'):
            return self._send(_stats_snapshot())
        if self.path.endswith('/uat/models-mode'):
            return self._send({'mode': _models_mode()})
        if self.path.endswith('/models'):
            return self._models_response()
        self._send({'error': 'not found'}, 404)

    def _models_response(self):
        """`GET /v1/models` 的可控回包（T108/T109 的探针现场）。

        形态尽量贴近 OpenAI 的模型清单（`object:list` + `data[].id`）：探针只判状态码，
        但别让"假的形状"成为下一个读这个端点的人的新困惑。
        """
        mode = _models_mode()
        if mode == 'ok':
            return self._send({'object': 'list',
                               'data': [{'id': 'mock-llm', 'object': 'model', 'owned_by': 'uat'}]})
        if mode == 'timeout':
            # 探针的客户端超时是 10s（llm_key_probe.go）；睡满 11.5s 让它自己放弃。
            # 刻意不做 200 兜底：那会把"超时"读成"ok"，是本节最坏的假绿形态。
            time.sleep(11.5)
            return self._send({'object': 'list', 'data': []})
        if mode == 'drop':
            # 半开连接：不发任何响应直接断开，客户端会拿到 EOF/连接错误。
            self.close_connection = True
            return
        code = int(mode)
        return self._send({'error': {'message': 'mock models mode %s' % mode,
                                     'type': 'mock_control', 'code': mode}}, code)

    def do_DELETE(self):
        if self.path.endswith('/uat/stats'):
            _stats_reset()
            return self._send({'ok': True})
        if self.path.endswith('/uat/models-mode'):
            _set_models_mode('ok')
            return self._send({'ok': True, 'mode': 'ok'})
        self._send({'error': 'not found'}, 404)

    # _send_sse —— 流式回执（★ 2026-11-01 DEF-P1-04/05 批新增）。
    # 为什么桩必须认 `stream:true`：客户端（llm.Client.StreamChat）在 **Content-Type 不是
    #   text/event-stream 时直接判"端点不支持流式"**，于是引擎走"透明回退非流式"那一档——
    #   结果是**整条 delta 链在 HTTP 级从来没有被走到过一次**：B1 的契约过滤器、B2 的
    #   "pro 档初翻静默／审校出流"这两件只有 Go 侧确定性假上游在证，UAT 矩阵一条帧都没收到。
    #   这是"有自动降级的链路，能交付不算验收"那一族（AGENTS §一·12）：回退让界面一切正常，
    #   而流式那条腿死着，屏幕上零症状。
    # 分片形态照客户端的解析口径来（`data:` 前缀 + choices[].delta.content + 尾包 usage +
    #   `data: [DONE]`），**按固定字节宽度切**而不是按词切：客户端要的是"多帧增量"这个形状，
    #   按空格切会在"源文本身是英文"那条回显支上退化成很少的帧。
    def _send_sse(self, content, pt, ct, reasoning='', finish='stop', reasoning_tokens=0):
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream')
        self.send_header('Cache-Control', 'no-cache')
        self.end_headers()

        def frame(obj):
            self.wfile.write(('data: ' + json.dumps(obj, ensure_ascii=False) + '\n\n').encode('utf-8'))

        # ★ 2026-12-04 D1：思考帧按 `delta.reasoning_content` 推下去，客户端只累计长度、
        #   绝不拼进正文（T105 就是靠这个形态证明隔离生效）。
        if reasoning:
            for i in range(0, len(reasoning), 96):
                frame({'id': 'mock-stream', 'object': 'chat.completion.chunk',
                       'choices': [{'index': 0,
                                    'delta': {'reasoning_content': reasoning[i:i + 96]},
                                    'finish_reason': None}]})
        step = 24
        chunks = [content[i:i + step] for i in range(0, len(content), step)]
        for piece in chunks:
            frame({'id': 'mock-stream', 'object': 'chat.completion.chunk',
                   'choices': [{'index': 0, 'delta': {'content': piece}, 'finish_reason': None}]})
        frame({'id': 'mock-stream', 'object': 'chat.completion.chunk',
               'choices': [{'index': 0, 'delta': {}, 'finish_reason': finish}]})
        # 尾包 usage（客户端读 prompt/completion/cached；include_usage 在请求里带上了 ⇒ 必须给）
        usage = {'prompt_tokens': pt, 'completion_tokens': ct, 'total_tokens': pt + ct}
        if reasoning_tokens:
            # D8：单列思考 token，客户端按 max(completion, reasoning) 计费。
            usage['completion_tokens_details'] = {'reasoning_tokens': reasoning_tokens}
        frame({'id': 'mock-stream', 'object': 'chat.completion.chunk', 'choices': [],
               'usage': usage})
        self.wfile.write(b'data: [DONE]\n\n')
        self.wfile.flush()

    def do_POST(self):
        n = int(self.headers.get('Content-Length', 0))
        raw = self.rfile.read(n)
        try:
            req = json.loads(raw) if raw else {}
        except Exception:
            return self._send({'error': 'bad json'}, 400)

        # ★ 2026-12-14 T108：`GET /v1/models` 的档位控制（ok/401/403/429/500/404/timeout/drop）。
        #   必须排在一切业务分派之前：它是夹具控制面，不是被翻译的请求。
        if self.path.endswith('/uat/models-mode'):
            if not _set_models_mode(req.get('mode')):
                return self._send({'error': 'bad mode', 'allowed': list(_MODELS_MODES)}, 400)
            return self._send({'ok': True, 'mode': _models_mode()})

        # ★ 2026-11-29 S5/T102：模型名即故障注入开关。为什么改请求模型而不是改库里的
        #   online_model：env `ONLINE_MODEL=mock-llm` 优先于库配置（llmsource 的 env>db 口径），
        #   改库根本不生效。档位卡按 stage_models 指到 uat-401，这里按请求体定点回 401。
        #   必须排在 /chat/completions 分支之前：故障要发生在 HTTP 出口，不能被假译文掩盖。
        if req.get('model') == 'uat-401':
            return self._send({'error': {'message': 'mock upstream unauthorized',
                                          'type': 'invalid_request_error',
                                          'code': 'invalid_api_key'}}, 401)

        if self.path.endswith('/chat/completions'):
            msgs = req.get('messages', [])
            last = next((m.get('content', '') for m in reversed(msgs) if isinstance(m, dict)), '')
            # ★ 目标语名只出现在 **system 指令**里（批量链把指令骨架上移为 system 消息，
            #   见 engine.BatchTranslate 的 B4 前缀重组），所以载荷分派必须看得见全部消息；
            #   而 prompt_kind/purity_response 两条判腿逻辑**照旧只看 last**，
            #   免得把分腿锚点的射程悄悄扩进系统提示词、改变定点触发腿的判定结果。
            all_text = '\n'.join(str(m.get('content', '')) for m in msgs if isinstance(m, dict))
            kind = prompt_kind(last)
            # ★ 2026-12-04 T107：记录每个**批量审校**请求的段数（锚点是 reviewBatchPrompt 的
            #   「下面是 N 条…」）。只认 review 腿——初翻/重翻提示词里没有这句，混进来会让
            #   T107 的 [8,8,4] 读数被别的腿污染。
            if kind == 'review':
                # ★ 2026-12-04 T104：每一次**审校腿拨号**各记一次（单段与批量都算）。
                #   它证明"复核腿真的被拨过"——只看成品保留 `④` 无法区分
                #   「C4 拒掉了坏润色稿」与「复核腿压根没跑」，那正是假绿的两条出路。
                _stat_dial('review')
                mb = re.search(r'下面是 (\d+) 条', last)
                if mb:
                    _stat_batch(int(mb.group(1)))
            # ★ 2026-12-04 T106：预算耗尽。**每一次拨号**都回 finish=length + 空正文 +
            #   completion≈95% 预算（与 reviewFailureReason 的判据同尺），于是 reviewDial
            #   的 2× 加宽重拨也拿不到正文，最终原因码必为 budget_exhausted。
            #   只认审校腿：初翻腿拿到空正文会把整单打成"未译出"，那是另一个缺陷。
            if REVBUDGET in all_text and kind == 'review':
                _stat_dial('budget')
                budget = int(req.get('max_tokens') or 0)
                used = (budget * 95 // 100) if budget > 0 else 1024
                if req.get('stream'):
                    return self._send_sse('', 120, used, reasoning=REASONING_TEXT * 24,
                                          finish='length', reasoning_tokens=used)
                return self._send({
                    'id': 'mock-budget', 'object': 'chat.completion',
                    'choices': [{'index': 0, 'message': {'role': 'assistant', 'content': ''},
                                 'finish_reason': 'length'}],
                    'usage': {'prompt_tokens': 120, 'completion_tokens': used,
                              'total_tokens': 120 + used,
                              'completion_tokens_details': {'reasoning_tokens': used}},
                })
            judge_reply = judge_response(all_text)
            rev_reply = rev_response(kind, last)
            if rev_reply is not None:
                content = rev_reply
            elif judge_reply is not None:
                content = judge_reply
            else:
                product_reply = product_fact_response(all_text)
                content = product_reply if product_reply is not None else fake_translate(last, all_text)
            pt = max(1, len(last) // 4 + 50)
            ct = max(1, len(content) // 4)
            # ★ 2026-11-01：`stream:true` 必须回 SSE（口径与为什么不回 JSON 那条见 _send_sse 的注释）。
            #   非流式请求**一律保持原形状**——A7/B2/B3/T34/T47 那几十条锁认的就是这个 JSON 体。
            if req.get('stream'):
                # ★ 2026-12-04 T105：只有审校腿带思考帧；思考串绝不进正文（D1 隔离），
                #   但字符数要进 /metrics（D1 观测），且尾包带上 reasoning_tokens（D8 计费）。
                if REVREASON in all_text and kind == 'review':
                    _stat_dial('reason')
                    return self._send_sse(content, pt, ct, reasoning=REASONING_TEXT * 200,
                                          reasoning_tokens=max(1, ct))
                return self._send_sse(content, pt, ct)
            msg = {'role': 'assistant', 'content': content}
            if REVREASON in all_text and kind == 'review':
                # 非流式回退（REVIEW_STREAM_FIRST=0）也要带思考字段：CallChat 按 D1 只认正文。
                _stat_dial('reason')
                msg['reasoning_content'] = REASONING_TEXT * 200
            return self._send({
                'id': 'mock-1', 'object': 'chat.completion',
                'choices': [{'index': 0, 'message': msg,
                             'finish_reason': 'stop'}],
                'usage': {'prompt_tokens': pt, 'completion_tokens': ct, 'total_tokens': pt + ct},
            })

        if self.path.endswith('/embeddings'):
            inp = req.get('input', [])
            if isinstance(inp, str):
                inp = [inp]
            data = []
            for i, t in enumerate(inp):
                h = hashlib.sha256(str(t).encode()).digest()
                v = [((x % 200) - 100) / 100.0 for x in h[:512]]
                v = v + [0.0] * (1024 - len(v))
                norm = math.sqrt(sum(x * x for x in v)) or 1.0
                data.append({'object': 'embedding', 'index': i,
                             'embedding': [x / norm for x in v]})
            return self._send({'object': 'list', 'data': data,
                               'usage': {'prompt_tokens': 10, 'total_tokens': 10}})

        self._send({'error': 'not found'}, 404)

if __name__ == '__main__':
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8901
    ThreadingHTTPServer(('127.0.0.1', port), H).serve_forever()
