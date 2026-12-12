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

	bizCommon "my.favorite/cclawservice/biz/common"
	pCommon "my.favorite/platformutility/common"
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

func BuildSectionMaterialDigest(section string, materials map[string]bizCommon.Artifact, budget int) (string, int) {
	if budget <= 0 || budget > sectionMaterialBudget {
		budget = sectionMaterialBudget
	}

	keywords := sectionMaterialKeywords[strings.ToLower(strings.TrimSpace(section))]
	names := make([]string, 0, len(materials))
	for name := range materials {
		names = append(names, name)
	}
	sort.Strings(names)

	var sb strings.Builder
	structuredUsed, totalUsed := 0, 0

	// 1. 结构化产物：**独立小预算**，用完即止，但绝不吃掉语料预算
	for _, name := range names {
		if strings.EqualFold(strings.TrimSpace(name), sectionMaterialCorpus) {
			continue
		}
		if structuredUsed >= sectionStructuredBudget || totalUsed >= budget {
			break
		}

		limit := sectionStructuredBudget - structuredUsed
		if rest := budget - totalUsed; rest < limit {
			limit = rest
		}

		body := materialText(materials[name], limit)
		if strings.TrimSpace(body) == "" {
			continue
		}

		header := "\n## [" + name + "]\n"
		sb.WriteString(header)
		sb.WriteString(body)
		sb.WriteString("\n")

		n := len([]rune(header)) + len([]rune(body))
		structuredUsed += n
		totalUsed += n
	}

	// 2. 语料：剩余预算全部给原始材料，按章节关键词排序 + 单份上限
	for _, name := range names {
		if !strings.EqualFold(strings.TrimSpace(name), sectionMaterialCorpus) {
			continue
		}
		if totalUsed >= budget {
			break
		}

		docs := loadMaterialDocs(materials[name])
		selected := selectSectionDocs(docs, keywords, budget-totalUsed, sectionPerDocCapacity)
		for _, doc := range selected {
			if totalUsed >= budget {
				break
			}

			limit := budget - totalUsed
			if limit > sectionPerDocCapacity {
				limit = sectionPerDocCapacity
			}

			text := pCommon.TruncateRunes(doc.Text, limit, "")
			header := "\n## [" + name + ":" + doc.File + "]\n"
			sb.WriteString(header)
			sb.WriteString(text)
			sb.WriteString("\n")
			totalUsed += len([]rune(header)) + len([]rune(text))
		}
	}

	return sb.String(), totalUsed
}

// loadMaterialDocs 把 parsed_context 产物拆成"一份文件一段正文"
func loadMaterialDocs(artifact bizCommon.Artifact) []materialDoc {
	path := strings.TrimSpace(artifact.AbsolutePath)
	if path == pCommon.BlankString || !strings.EqualFold(filepath.Ext(path), ".json") {
		// 非 JSON 语料：整体作为一份，仍可被预算/关键词流程处理
		body := materialText(artifact, 0)
		if strings.TrimSpace(body) == pCommon.BlankString {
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
			if strings.TrimSpace(page.Content) == pCommon.BlankString {
				continue
			}
			sb.WriteString(fmt.Sprintf("[p%d] ", page.Page)) // 写入页码
			sb.WriteString(page.Content)
			sb.WriteString("\n")
		}

		text := strings.TrimSpace(sb.String())
		if text == pCommon.BlankString {
			continue
		}

		file := strings.TrimSpace(doc.File)
		if file == pCommon.BlankString {
			file = strings.TrimSpace(doc.Name)
		}
		docs = append(docs, materialDoc{File: file, Text: text, Order: idx})
	}

	return docs
}

// selectSectionDocs 先取"锚点材料"，再按章节关键词补齐
func selectSectionDocs(docs []materialDoc, keywords []string, budget, perDocCap int) []materialDoc {
	if len(docs) == 0 || budget <= 0 {
		return nil
	}
	if perDocCap <= 0 {
		perDocCap = budget
	}

	anchorBudget := int(float64(budget) * sectionAnchorBudgetRatio)
	if anchorBudget < perDocCap {
		anchorBudget = perDocCap
	}

	selected := make([]materialDoc, 0, sectionMaterialMaxFiles)
	taken := make(map[string]bool, len(docs))
	used := 0

	// 1. 锚点材料：保持原始顺序，各自受单份上限约束
	for _, doc := range docs {
		if len(selected) >= sectionMaterialMaxFiles || used >= anchorBudget {
			break
		}
		if !matchAnyPattern(doc.File, sectionAnchorPatterns) {
			continue
		}

		limited := doc
		limited.Text = pCommon.TruncateRunes(doc.Text, perDocCap, "")
		if strings.TrimSpace(limited.Text) == "" {
			continue
		}

		selected = append(selected, limited)
		taken[doc.File] = true
		used += len([]rune(limited.Text))
	}

	// 2. 其余按章节关键词排序补齐
	for _, doc := range selectMaterialDocs(docs, keywords, budget-used, perDocCap) {
		if len(selected) >= sectionMaterialMaxFiles || used >= budget {
			break
		}
		if taken[doc.File] {
			continue
		}

		selected = append(selected, doc)
		taken[doc.File] = true
		used += len([]rune(doc.Text))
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

// selectMaterialDocs 关键词打分 + 排序 + 截断到预算
func selectMaterialDocs(docs []materialDoc, keywords []string, budget, perDocCap int) []materialDoc {
	if len(docs) == 0 || budget <= 0 {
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

	selected := make([]materialDoc, 0, sectionMaterialMaxFiles)
	used := 0
	for _, doc := range scored {
		if len(selected) >= sectionMaterialMaxFiles || used >= budget {
			break
		}

		limit := budget - used
		if limit > perDocCap {
			limit = perDocCap
		}

		body := pCommon.TruncateRunes(doc.Text, limit, "")
		if strings.TrimSpace(body) == "" {
			continue
		}

		doc.Text = body
		selected = append(selected, doc)
		used += len([]rune(body))
	}

	return selected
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
		if keyword == pCommon.BlankString {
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
