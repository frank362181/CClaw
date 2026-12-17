package npa

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"my.favorite/cclawservice/biz/common"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
)

func ArtifactText(artifact *dataobject.TArtifact) string {
	if artifact == nil {
		return ""
	}
	fields := DecodeArtifactFields(artifact.FieldsJson)
	if content := strings.TrimSpace(fields[common.ArtifactContentField]); content != "" {
		return content
	}

	path := strings.TrimSpace(artifact.Ref)
	if path == "" {
		path = strings.TrimSpace(fields["path"])
	}
	if path == "" {
		return ""
	}

	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > MaxDraftArtifactBytes {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func DecodeArtifactFields(fieldsJson string) map[string]string {
	fields := make(map[string]string, 8)
	if strings.TrimSpace(fieldsJson) == "" {
		return fields
	}
	if err := pCommon.UnmarshalJson(fieldsJson, &fields); err != nil {
		return make(map[string]string, 1)
	}
	return fields
}

func ExtractNpaAmounts(text string) (*float64, *float64) {
	loan := pickAmountByPriority(text, npaLoanAmountRe, npaLoanAmountLabels)
	def := pickAmountByPriority(text, npaDefaultAmountRe, npaDefaultAmountLabels)
	return loan, def
}

// ================================ 金额抽取 ================================
//
// 当前 extracted_metrics 只有身份/合同编号类字段，没有金额；这里从 draft
// 报告正文中按业务标签抽取。数组顺序即优先级：命中越靠前的标签优先。
// 若后续业务有了结构化金额产物，直接替换 extractNpaAmounts 即可。

const npaAmountPattern = `([0-9][0-9,]*(?:\.[0-9]+)?)[ \t]*(亿元|万元|元)`

var (
	npaLoanAmountLabels = []string{
		"循环借款额度", "贷款总额", "贷款金额", "贷款本金", "借款本金",
		"借款金额", "授信额度", "贷款额度", "债权本金", "本金余额", "积欠本金",
	}

	npaDefaultAmountLabels = []string{
		"违约金额", "违约本金", "违约债务", "逾期金额", "逾期本金",
		"欠款金额", "欠款本金", "合计债权", "债权合计", "暂合计",
		"合计债务", "债务合计", "合计债权额", "债务总额", "债权总额",
		"固定债权敞口", "债权敞口", "债务敞口", "合计",
	}

	npaLoanAmountRe    = buildLabeledAmountRegexp(npaLoanAmountLabels)
	npaDefaultAmountRe = buildLabeledAmountRegexp(npaDefaultAmountLabels)
)

func buildLabeledAmountRegexp(labels []string) *regexp.Regexp {
	quoted := make([]string, len(labels))
	for i, label := range labels {
		quoted[i] = regexp.QuoteMeta(label)
	}
	// 标签与金额之间允许少量连接词/符号（如“为/约/达/人民币/：/|”），
	// 但限制 12 个字符且不跨行，避免跨句误匹配。
	pattern := `(` + strings.Join(quoted, "|") + `)[^0-9\n]{0,12}?` + npaAmountPattern
	return regexp.MustCompile(pattern)
}

func pickAmountByPriority(text string, re *regexp.Regexp, labels []string) *float64 {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	rank := make(map[string]int, len(labels))
	for i, label := range labels {
		rank[label] = i
	}

	bestRank := len(labels) + 1
	var bestValue *float64
	for _, match := range re.FindAllStringSubmatch(text, -1) {
		if len(match) < 4 {
			continue
		}
		r, ok := rank[match[1]]
		if !ok || r >= bestRank {
			continue
		}
		value, ok := parseNpaAmount(match[2], match[3])
		if !ok {
			continue
		}
		bestRank = r
		bestValue = new(value)
		if bestRank == 0 {
			break
		}
	}
	return bestValue
}

func parseNpaAmount(number, unit string) (float64, bool) {
	cleaned := strings.ReplaceAll(strings.TrimSpace(number), ",", "")
	value, err := strconv.ParseFloat(cleaned, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	switch unit {
	case "亿元":
		value *= 1e8
	case "万元":
		value *= 1e4
	}
	return math.Round(value*100) / 100, true
}

// 创建报告目录
func ensureReportDir(reportDir string) error {
	dir := strings.TrimSpace(reportDir)
	if dir == common.BizBlankString {
		return nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}

	return nil
}

// reportRoot 报告产出的根目录:<workspace>/reports
func reportRoot(workspaceRoot string) string {
	root := strings.TrimSpace(workspaceRoot)
	if root == common.BizBlankString {
		return common.BizBlankString
	}

	return filepath.Join(root, ReportDirName)
}

// reportDir 单个案件的报告产出目录:<workspace>/reports/<档案号>
func reportDir(workspaceRoot, archiveNo string) string {
	root := reportRoot(workspaceRoot)
	no := strings.TrimSpace(archiveNo)
	if root == common.BizBlankString || no == common.BizBlankString {
		return common.BizBlankString
	}

	return filepath.Join(root, no)
}

// generateDocumentNo 生成档案编号,并在 outputRoot 下创建同名目录作为报告产出目录
// outputRoot 应为 <workspace>/reports(见 reportRoot):报告与原始材料必须同级分开
func generateDocumentNo(outputRoot string, prefix string) string {
	datePart := time.Now().Format("20060102") // 日期格式化
	outputRoot = strings.TrimSpace(outputRoot)
	prefix = strings.TrimSpace(prefix)

	if outputRoot != common.BizBlankString {
		outputRoot = common.ResolveRealPath(outputRoot)
	}

	for attempt := 0; attempt < 8; attempt++ {
		candidate := fmt.Sprintf("%s-%s-%s", prefix, datePart, randomSuffix())
		if outputRoot == common.BizBlankString {
			return candidate
		}

		if _, err := os.Stat(filepath.Join(outputRoot, candidate)); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			// 路径不可越权(权限/父目录不可读)时无法判断重名:直接返回编号,避免无意义重试
			return candidate
		}

		return candidate
	}

	return fmt.Sprintf("%s-%s-%d", prefix, datePart, time.Now().UnixNano())
}

func getNPARoleStringPrompt(role string) string {
	promptString := "你是公司的个贷不良资产首席分析师。"
	switch strings.ToLower(role) {
	case "evaluator":
		promptString = "你是报告质控评审专家，负责判定报告是否可交付。"
	case "analyst":
		promptString = "你是公司的个贷不良资产首席分析师。"
	}

	promptString = promptString + "\n" + "要求：全部使用简体中文；结论必须有材料支撑；不要输出与本次任务无关的内容；" +
		"不要编造材料中不存在的当事人、编号、金额与日期。"

	return promptString
}

func getSectionTitle(section string) string {
	key := strings.ToLower(strings.TrimSpace(section))
	if key == common.BizBlankString {
		return common.BizBlankString
	}

	if title, ok := sectionHeading[key]; ok {
		return title
	}

	return strings.TrimSpace(section)
}

func getHeadingTitle(section string) string {
	title := getSectionTitle(section)
	if title == "" {
		return ""
	}

	return "## " + title
}

// stripLeadingString 剥掉正文开头属于"本段标题"的 `#`/`##` 行。
// 只处理开头连续的标题行与空行；遇到第一行业务正文立即停止，
// `###` 及更深层级（（一）/1. 等正文小节）一律保留
func stripLeadingString(text, section string, maxStrip int) string {
	if strings.TrimSpace(section) == "" || strings.TrimSpace(text) == "" {
		return text
	}

	if maxStrip <= 0 {
		maxStrip = 2
	}

	lines := strings.Split(text, "\n")
	cut, stripped := 0, 0
	for cut < len(lines) && stripped < maxStrip {
		line := strings.TrimSpace(lines[cut])
		if line == "" {
			cut++ // 允许标题前的空行
			continue
		}
		if !isSectionHeadingLine(line, section) {
			break
		}
		cut++
		stripped++
	}

	if stripped == 0 {
		return text
	}

	return strings.TrimSpace(strings.Join(lines[cut:], "\n"))
}

// getSectionOutputBudgetTokens 每个章节的预算输出token,若未配置则 为 0
func getSectionOutputBudgetTokens(section string) int {
	return sectionOutputTBudgetTokens[strings.ToLower(section)]
}

const documentNoRandLen = 6
const documentNoAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func randomSuffix() string {
	buf := make([]byte, documentNoRandLen)
	if _, err := rand.Read(buf); err != nil {
		fmt.Printf("%06d", time.Now().UnixNano()%1000000)
	}

	out := make([]byte, documentNoRandLen)
	for i, b := range buf {
		out[i] = documentNoAlphabet[int(b)%len(documentNoAlphabet)]
	}

	return string(out)
}

func intField(fields map[string]string, key string) (int, bool) {
	text, ok := fields[key]
	if !ok {
		return 0, false
	}

	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0, false
	}

	return value, true
}

func boolField(fields map[string]string, key string) bool {
	return strings.EqualFold(strings.TrimSpace(fields[key]), "true")
}

// 这里单独定义,避免对platformutility的引用
func parseJSONFields(text string) map[string]string {
	fields := make(map[string]string, 32)
	var payload interface{}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return fields
	}
	var walk func(prefix string, v interface{})
	walk = func(prefix string, v interface{}) {
		switch typed := v.(type) {
		case map[string]interface{}:
			for k, child := range typed {
				key := k
				if prefix != "" {
					key = prefix + "." + k
				}
				walk(key, child)
			}
		case float64:
			fields[prefix] = strconv.FormatInt(int64(typed), 10)
		case string:
			fields[prefix] = typed
		}
	}
	walk("", payload)
	return fields
}

func checkSectionComplete(draft string) VerifyFinding {
	//先查降级占位符
	if offsets := findDegradedSection(draft); len(offsets) > 0 {
		return VerifyFinding{
			Code:   "section_complete",
			Detail: "有 " + strconv.Itoa(len(offsets)) + " 段是降级占位符，交付前必须人工补写：" + strings.Join(offsets, "、"),
			Fail:   true,
		}
	}

	missing := make([]string, 0, len(sectionTitles))
	for _, title := range sectionTitles {
		if !strings.Contains(draft, title) {
			missing = append(missing, title)
		}
	}
	if len(missing) > 0 {
		return VerifyFinding{Code: "section_complete", Detail: "缺章节：" + strings.Join(missing, "、"), Fail: true}
	}
	if len([]rune(draft)) < 1200 {
		return VerifyFinding{Code: "section_complete", Detail: "正文过短（" + strconv.Itoa(len([]rune(draft))) + " 字），疑似未成稿", Fail: true}
	}
	return VerifyFinding{Code: "section_complete", Detail: "7 个章节齐全", Passed: true}
}

func checkCitations(draft string) VerifyFinding {
	citations := citationPattern.FindAllString(draft, -1)
	if len(citations) < 5 {
		return VerifyFinding{
			Code:   "citation_exist",
			Detail: "引用标记仅 " + strconv.Itoa(len(citations)) + " 处，少于 5 处",
			Fail:   true,
		}
	}

	noPage := 0
	for _, citation := range citations {
		if !citePagePattern.MatchString(citation) {
			noPage++
		}
	}

	if float64(noPage)/float64(len(citations)) > 0.1 {
		return VerifyFinding{
			Code:   "citation_exist",
			Detail: fmt.Sprintf("引用 %d 处，其中 %d 处缺页码（如「p页码待补充」），无法核验", len(citations), noPage),
		}
	}
	return VerifyFinding{
		Code:   "citations_exist",
		Detail: fmt.Sprintf("引用 %d 处，均带有页码", len(citations)),
		Passed: true}
}

func checkNumbersTraceable(draft, corpus string) VerifyFinding {
	if strings.TrimSpace(draft) == "" {
		return VerifyFinding{Code: "numbers_traceable", Detail: "报告为空", Fail: true}
	}
	corpus = strings.ReplaceAll(corpus, ",", "")
	numbers := numberPattern.FindAllString(draft, -1)
	if len(numbers) == 0 {
		return VerifyFinding{Code: "numbers_traceable", Detail: "报告中未出现可核对数字", Passed: true}
	}

	hit := 0
	for _, n := range numbers {
		if strings.Contains(corpus, strings.ReplaceAll(n, ",", "")) {
			hit++
		}
	}

	rate := float64(hit) / float64(len(numbers))
	if rate < 0.9 {
		return VerifyFinding{
			Code:   "numbers_traceable",
			Detail: "可追溯比例 " + strconv.FormatFloat(rate*100, 'f', 1, 64) + "%（" + strconv.Itoa(hit) + "/" + strconv.Itoa(len(numbers)) + "），低于 90%",
			Fail:   true,
		}
	}
	return VerifyFinding{Code: "numbers_traceable", Detail: "可追溯比例 " + strconv.FormatFloat(rate*100, 'f', 1, 64) + "%", Passed: true}
}

func checkNoInvention(draft, corpus string) VerifyFinding {
	ids := idCardPattern.FindAllString(draft, -1)
	if len(ids) == 0 {
		return VerifyFinding{Code: "no_invention", Detail: "未出现身份证号", Passed: true}
	}

	unknown := make([]string, 0, len(ids))
	for _, id := range ids {
		if !strings.Contains(corpus, id) {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		return VerifyFinding{Code: "no_invention", Detail: "报告中出现材料里没有的身份证号：" + strings.Join(unknown, "、"), Fail: true}
	}
	return VerifyFinding{Code: "no_invention", Detail: "身份证号均可在材料中找到", Passed: true}
}

func checkMaterialsConsistent(req VerifyRequest) VerifyFinding {
	fields := parseJSONFields(req.MetricsJson)
	if len(fields) == 0 {
		fields = parseJSONFields(req.MetricsText)
	}

	// 材料份数在 npa_extract_metrics 产物里的真实字段名：
	//   summary.documents_unique（去重后的实际抽取份数）
	//   summary.materials_declared（材料清单声明的份数）
	//   summary.files（历史字段，仅作兜底）
	files := 0
	for _, key := range []string{"summary.documents_unique", "summary.materials_declared", "summary.files"} {
		if value, ok := intField(fields, key); ok && value > 0 {
			files = value
			break
		}
	}

	if files <= 0 {
		return VerifyFinding{
			Code:   "materials_consistent",
			Detail: "指标产物未提供材料份数（documents_unique/materials_declared），无法对账",
			Fail:   false,
		}
	}

	// 指标侧自身对账结论（materials_check.match）也一并采信
	if match, ok := fields["summary.materials_check.match"]; ok && strings.EqualFold(match, "false") {
		return VerifyFinding{
			Code:   "materials_consistent",
			Detail: "指标抽取阶段已判定材料份数不一致（materials_check.match=false），请先修复 ingest/extract",
			Fail:   true,
		}
	}

	if m := materialLine.FindStringSubmatch(req.Draft); len(m) == 2 {
		if claimed, err := strconv.Atoi(m[1]); err == nil && claimed != files {
			return VerifyFinding{
				Code:   "materials_consistent",
				Detail: "报告称 " + strconv.Itoa(claimed) + " 份材料，指标产物为 " + strconv.Itoa(files) + " 份",
				Fail:   true,
			}
		}
	}

	return VerifyFinding{Code: "materials_consistent", Detail: "材料份数一致：" + strconv.Itoa(files) + " 份", Passed: true}
}

// 返回降级占位符所在的章节标题,用于告警文案
func findDegradedSection(draft string) []string {
	if !strings.Contains(draft, common.DegradedSectionMarker) {
		return nil
	}

	lines := strings.Split(draft, "\n")
	found := make([]string, 0, 4)
	lastTitle := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			lastTitle = strings.TrimLeft(trimmed, "# ")
		}

		if strings.Contains(trimmed, common.DegradedSectionMarker) {
			if lastTitle == common.BizBlankString {
				lastTitle = trimmed
			}

			found = append(found, lastTitle)
		}
	}

	return found
}

func isSectionHeadingLine(line, section string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}

	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}

	if level == 0 || level > 2 {
		return false
	}

	rest := common.NormalizeHeadingText(trimmed[level:])
	if rest == "" {
		return false
	}

	for _, alias := range sectionHeadingAliases(section) {
		if alias == "" {
			continue
		}
		if rest == alias || strings.Contains(rest, alias) {
			return true
		}
	}

	return false
}

// sectionHeadingAliases 章节的可识别标题候选（已归一化）
func sectionHeadingAliases(section string) []string {
	key := strings.ToLower(strings.TrimSpace(section))
	if key == "" {
		return nil
	}

	aliases := []string{common.NormalizeHeadingText(key)}
	title, ok := sectionHeading[key]
	if !ok {
		return aliases
	}

	full := common.NormalizeHeadingText(title) // 基本信息
	aliases = append(aliases, full)

	trimmed := strings.TrimLeftFunc(full, func(r rune) bool {
		return unicode.IsDigit(r) || strings.ContainsRune("一二三四五六七八九十", r)
	})

	if trimmed != "" && trimmed != full {
		aliases = append(aliases, full)
	}

	return aliases
}

func materialText(artifact common.Artifact, limit int) string {
	raw := strings.TrimSpace(artifact.Context)
	if raw == common.BizBlankString && artifact.AbsolutePath != common.BizBlankString {
		data, err := os.ReadFile(artifact.AbsolutePath)
		if err == nil {
			if strings.EqualFold(filepath.Ext(artifact.AbsolutePath), ".json") {
				raw = common.FlattenJSONEx(data)
			} else {
				raw = string(data)
			}
		}
	}

	if limit <= 0 || limit > defaultSopCheckCorpusCapacity {
		limit = defaultSopCheckCorpusCapacity
	}

	if len([]rune(raw)) > limit {
		raw = common.TruncateRunes(raw, limit, common.TruncatedMarker)
	}

	return raw
}

func materialRaw(artifact common.Artifact, limit int) string {
	raw := strings.TrimSpace(artifact.Context)
	if artifact.AbsolutePath != common.BizBlankString {
		if data, err := os.ReadFile(artifact.AbsolutePath); err == nil {
			raw = string(data)
		}
	}
	if limit > 0 && len([]rune(raw)) > limit {
		raw = common.TruncateRunes(raw, limit, common.TruncatedMarker)
	}

	return raw
}

func stableCommonMaterialText(artifact common.Artifact, limit int) string {
	raw := strings.TrimSpace(artifact.Context)
	if raw == common.BizBlankString && artifact.AbsolutePath != common.BizBlankString {
		if data, err := os.ReadFile(artifact.AbsolutePath); err == nil {
			if strings.EqualFold(filepath.Ext(artifact.AbsolutePath), ".json") {
				if stable, ok := stripVolatileMaterialJSON(data); ok {
					raw = stable
				} else {
					raw = common.FlattenJSONEx(data)
				}
			} else {
				raw = string(data)
			}
		}
	} else if raw != common.BizBlankString && strings.HasPrefix(raw, "{") {
		if stable, ok := stripVolatileMaterialJSON([]byte(raw)); ok {
			raw = stable
		}
	}

	if limit <= 0 || limit > defaultSopCheckCorpusCapacity {
		limit = defaultSopCheckCorpusCapacity
	}

	if len([]rune(raw)) > limit {
		raw = common.TruncateRunes(raw, limit, common.TruncatedMarker)
	}

	return raw
}

// 公共结构化产物 JSON里"每轮必变、且与内容无关"的元数据字段
// 它们位于material_metrics JSON的最前面,如果留在公共材料段开头,每一次run的公共前缀都会在system之后几百token
// 处分叉 -> 跨轮次完全不中cache
var volatileMaterialKey = []string{
	"run_id", "run_dir", "manifest_file", "processed_at", "input",
}

// 提出JSON 里的易变元数据字段,并以确定性格式输出
// encoding/json对 map按 key 排序,同一份内容每次输出逐字节一致
func stripVolatileMaterialJSON(data []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber() // 保留原始数字格式,避免 float64 精度/格式漂移

	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return common.BizBlankString, false
	}

	for _, key := range volatileMaterialKey {
		delete(root, key)
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent(common.BizBlankString, " ")
	if err := enc.Encode(root); err != nil {
		return common.BizBlankString, false
	}

	return strings.TrimSpace(buf.String()), true
}
