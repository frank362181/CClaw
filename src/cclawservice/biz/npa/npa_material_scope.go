/**
* 按章节裁剪材料:compose 的每一段只带"与该章节主题相关"的原始材料
*
* 背景:parsed_context 是全案 所有材料的正文(约 6 万 runes)
*	  串行模式下都是整份材料喂入 -> prompt 膨胀到 20 万 token,实际上每段只关心
*	  其中的很小的一部分
*
* 策略:
*	1.结构化产物(extracted_metrics / 前序章节 draft)优先切全量带入;
*	2.语料(parsed_context)按文件名+正文开头打分,按分数降序取前N份;
*	3.相关材料为空(关键词一个都没命中)时,回退为原来的顺序填充,保证不丢信息
**/

package npa

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"my.favorite/cclawservice/biz/common"
)

const (
	sectionMaterialBudget   = 40000 // 每段带入的材料正文上限（rune）
	sectionStructuredBudget = 9000  //

	// 单份语料上限:保证"广度"而不是让一份大的PDF吃光预算
	sectionPerDocCapacity   = 3500
	sectionMaterialMaxFiles = 16  // 每段最多带几份语料文件
	sectionMaterialHeadRune = 400 // 打分只看正文前 N 字，避免正文噪声拉高无关文件
	sectionMaterialCorpus   = "parsed_context"

	// 锚点材料最多占语料预算的比例
	sectionAnchorBudgetRatio = 0.6
)

// 章节 → 相关材料关键词（命中文件名或正文开头即得分）
var sectionMaterialKeywords = map[string][]string{
	"basic_info": {"身份证", "户口", "结婚证", "离婚证", "基础资料", "个人信息", "婚姻", "笔录", "上诉状"},
	"contracts":  {"借款合同", "保证合同", "借据", "入账", "放款", "合同编号", "判决"},
	"collateral": {"保证", "担保", "抵押", "质押", "不动产权", "他项权", "查封", "拍卖", "询价", "执行告知"},
	"litigation": {"判决", "裁定", "上诉", "执行", "查封", "拍卖", "开庭", "笔录", "催收", "终本", "起诉"},
	"valuation":  {"评估", "询价", "拍卖", "成交", "处置", "受偿", "分配", "欠息", "利息", "罚息", "终本"},
	"risk":       {"催收", "欠息", "逾期", "执行", "查封", "终本", "撤回", "拍卖", "询价", "告知书", "受偿"},
	"conclusion": {"判决", "执行", "欠息", "评估", "询价", "拍卖"},
}

// 公共结构化产物白名单:所有章节都会依赖,且内容完全一致的产物
var sectionCommonArtifact = map[string]bool{
	"extracted_metrics": true,
}

var sectionAnchorPatterns = []string{
	"判决", "终本裁定", "询价", "执行情况告知",
}

// materialDoc 一份语料文件
type materialDoc struct {
	File  string
	Text  string
	Score int
	Order int
}

type parsedContextPayload struct {
	Documents []struct {
		File    string `json:"file"`
		Name    string `json:"name"`
		Context []struct {
			Page    int    `json:"page"`
			Content string `json:"content"`
		} `json:"context"`
	} `json:"documents"`
}

// BuildSectionMaterialDigest 按章节裁剪材料,拼接成公共段 + 章节专属段
func BuildSectionMaterialDigest(section string, materials map[string]common.Artifact, budget int) common.SopMaterialDigest {
	if budget <= 0 || budget > sectionMaterialBudget {
		budget = sectionMaterialBudget
	}

	keywords := sectionMaterialKeywords[strings.ToLower(strings.TrimSpace(section))]
	names := make([]string, 0, len(materials))
	for name := range materials {
		names = append(names, name)
	}
	sort.Strings(names)

	var (
		commonSB    strings.Builder
		sectionSB   strings.Builder
		commonUsed  int
		sectionUsed int
	)

	// ---- 1. 公共段：公共结构化产物（所有章节内容一致）----
	commonStructuredUsed := 0
	for _, name := range names {
		if !isCommonStructuredArtifact(name) {
			continue
		}
		if commonStructuredUsed >= sectionStructuredBudget || commonUsed >= budget {
			break
		}
		limit := sectionStructuredBudget - commonStructuredUsed
		if rest := budget - commonUsed; rest < limit {
			limit = rest
		}
		body := stableCommonMaterialText(materials[name], limit)
		if strings.TrimSpace(body) == "" {
			continue
		}
		header := "\n## [" + name + "]\n"
		commonSB.WriteString(header)
		commonSB.WriteString(body)
		commonSB.WriteString("\n")
		n := len([]rune(header)) + len([]rune(body))
		commonStructuredUsed += n
		commonUsed += n
	}

	// ---- 2. 公共段：锚点材料（只看文件名、保持原始顺序，与章节关键词无关）----
	docs := loadMaterialDocs(materials[sectionMaterialCorpus])
	taken := make(map[string]bool, len(docs))

	corpusBudget := budget - commonUsed // 只用公共段已用量算，保证各章节锚点选择一致
	if corpusBudget < 0 {
		corpusBudget = 0
	}
	anchorBudget := int(float64(corpusBudget) * sectionAnchorBudgetRatio)
	if anchorBudget < sectionPerDocCapacity {
		anchorBudget = sectionPerDocCapacity
	}
	if anchorBudget > corpusBudget {
		anchorBudget = corpusBudget
	}

	anchorCount, anchorTextUsed := 0, 0
	for _, doc := range docs {
		if anchorCount >= sectionMaterialMaxFiles || anchorTextUsed >= anchorBudget {
			break
		}
		if !matchAnyPattern(doc.File, sectionAnchorPatterns) {
			continue
		}
		limit := anchorBudget - anchorTextUsed
		if limit > sectionPerDocCapacity {
			limit = sectionPerDocCapacity
		}
		if rest := budget - commonUsed; rest < limit {
			limit = rest
		}
		if limit <= 0 {
			break
		}
		text := common.TruncateRunes(doc.Text, limit, "")
		if strings.TrimSpace(text) == "" {
			continue
		}
		header := "\n## [" + sectionMaterialCorpus + ":" + doc.File + "]\n"
		commonSB.WriteString(header)
		commonSB.WriteString(text)
		commonSB.WriteString("\n")
		commonUsed += len([]rune(header)) + len([]rune(text))
		anchorTextUsed += len([]rune(text))
		anchorCount++
		taken[doc.File] = true
	}

	// ---- 3. 专属段：章节专属结构化产物（如 conclusion 依赖的前序 draft）----
	// 结构化预算独立于公共段：专属段不能反过来挤占公共段，否则各章节公共前缀会不一致
	sectionStructuredUsed := 0
	for _, name := range names {
		if isCorpusArtifact(name) || isCommonStructuredArtifact(name) {
			continue
		}
		if sectionStructuredUsed >= sectionStructuredBudget || commonUsed+sectionStructuredUsed >= budget {
			break
		}
		limit := sectionStructuredBudget - sectionStructuredUsed
		if rest := budget - commonUsed - sectionStructuredUsed; rest < limit {
			limit = rest
		}
		body := materialText(materials[name], limit)
		if strings.TrimSpace(body) == "" {
			continue
		}
		header := "\n## [" + name + "]\n"
		sectionSB.WriteString(header)
		sectionSB.WriteString(body)
		sectionSB.WriteString("\n")
		n := len([]rune(header)) + len([]rune(body))
		sectionStructuredUsed += n
		sectionUsed += n
	}

	// ---- 4. 专属段：按章节关键词补选语料 ----
	remainingBudget := budget - commonUsed - sectionUsed
	remainingFiles := sectionMaterialMaxFiles - anchorCount
	for _, doc := range selectKeywordDocs(docs, keywords, remainingBudget, sectionPerDocCapacity, remainingFiles, taken) {
		header := "\n## [" + sectionMaterialCorpus + ":" + doc.File + "]\n"
		need := len([]rune(header)) + len([]rune(doc.Text))
		if commonUsed+sectionUsed+need > budget {
			break
		}
		sectionSB.WriteString(header)
		sectionSB.WriteString(doc.Text)
		sectionSB.WriteString("\n")
		sectionUsed += need
	}

	return common.SopMaterialDigest{
		Common:      commonSB.String(),
		CommonUsed:  commonUsed,
		Section:     sectionSB.String(),
		SectionUsed: sectionUsed,
	}
}

func isCorpusArtifact(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), sectionMaterialCorpus)
}

func isCommonStructuredArtifact(name string) bool {
	if isCorpusArtifact(name) {
		return false
	}

	return sectionCommonArtifact[strings.ToLower(strings.TrimSpace(name))]
}

// loadMaterialDocs 把 parsed_context 产物拆成"一份文件一段正文"
func loadMaterialDocs(artifact common.Artifact) []materialDoc {
	path := strings.TrimSpace(artifact.AbsolutePath)
	if path == common.BizBlankString || !strings.EqualFold(filepath.Ext(path), ".json") {
		// 非 JSON 语料：整体作为一份，仍可被预算/关键词流程处理
		body := materialText(artifact, 0)
		if strings.TrimSpace(body) == common.BizBlankString {
			return nil
		}
		return []materialDoc{{File: artifact.Name, Text: body}}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}

	var payload parsedContextPayload
	if err = json.Unmarshal(data, &payload); err != nil || len(payload.Documents) == 0 {
		return nil
	}

	docs := make([]materialDoc, 0, len(payload.Documents))
	for idx, doc := range payload.Documents {
		var sb strings.Builder
		for _, page := range doc.Context {
			if strings.TrimSpace(page.Content) == common.BizBlankString {
				continue
			}
			sb.WriteString(fmt.Sprintf("[p%d] ", page.Page)) // 写入页码
			sb.WriteString(page.Content)
			sb.WriteString("\n")
		}

		text := strings.TrimSpace(sb.String())
		if text == common.BizBlankString {
			continue
		}

		file := strings.TrimSpace(doc.File)
		if file == common.BizBlankString {
			file = strings.TrimSpace(doc.Name)
		}
		docs = append(docs, materialDoc{File: file, Text: text, Order: idx})
	}

	return docs
}

// selectKeywordDocs 按章节关键词打分补选语料
// taken 中的文件不重复选；返回的文档已按预算截断
func selectKeywordDocs(docs []materialDoc, keywords []string, budget, perDocCap, maxFiles int, taken map[string]bool) []materialDoc {
	if len(docs) == 0 || budget <= 0 || maxFiles <= 0 {
		return nil
	}
	if perDocCap <= 0 {
		perDocCap = budget
	}

	scored := make([]materialDoc, len(docs))
	copy(scored, docs)
	for idx := range scored {
		scored[idx].Score = scoreMaterialDoc(scored[idx], keywords)
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].Score == scored[j].Score {
			return scored[i].Order < scored[j].Order
		}
		return scored[i].Score > scored[j].Score
	})

	hasHit := false
	for _, doc := range scored {
		if doc.Score > 0 {
			hasHit = true
			break
		}
	}
	if !hasHit {
		sort.SliceStable(scored, func(i, j int) bool { return scored[i].Order < scored[j].Order })
	}

	selected := make([]materialDoc, 0, maxFiles)
	used := 0
	for _, doc := range scored {
		if len(selected) >= maxFiles || used >= budget {
			break
		}
		if taken[doc.File] {
			continue
		}

		limit := budget - used
		if limit > perDocCap {
			limit = perDocCap
		}

		body := common.TruncateRunes(doc.Text, limit, "")
		if strings.TrimSpace(body) == "" {
			continue
		}

		doc.Text = body
		selected = append(selected, doc)
		taken[doc.File] = true
		used += len([]rune(body))
	}

	return selected
}

func matchAnyPattern(text string, patterns []string) bool {
	for _, pattern := range patterns {
		if pattern != "" && strings.Contains(text, pattern) {
			return true
		}
	}

	return false
}

// scoreMaterialDoc 关键词命中计分（文件名权重 3，正文开头权重 1）
func scoreMaterialDoc(doc materialDoc, keywords []string) int {
	if len(keywords) == 0 {
		return 0
	}

	head := []rune(doc.Text)
	if len(head) > sectionMaterialHeadRune {
		head = head[:sectionMaterialHeadRune]
	}
	headText := strings.ToLower(string(head))
	fileText := strings.ToLower(doc.File)

	score := 0
	for _, keyword := range keywords {
		if keyword == common.BizBlankString {
			continue
		}
		lower := strings.ToLower(keyword)
		if strings.Contains(fileText, lower) {
			score += 3
		}
		if strings.Contains(headText, lower) {
			score++
		}
	}

	return score
}
