/**
* 派生指标氟酸
*
* 定位: **报告内容算数自洽性**校验,不引入业务口径假设
* 	- 结构化指标产物(extracted_metrics)本身没有金额字段(只有身份/编号类字段)
*	  所以派生指标只能从"报告的断言"出发做逆向复算
*	- 只报"算错",不报"算不出":无法复算时Passed = true,不产Gap,避免通知噪声
**/

package npa

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	pCommon "my.favorite/platformutility/common"
)

const (
	derivedToleranceRatio = 0.005 //相对容差 0.5%
	derivedToleranceAbs   = 1.0   // 绝对容差 1 元
	derivedMaxDetail      = 3     // 最多回报几条不一致
)

var (
	// parenSumPattern 括号求和断言：2,135,611元（840,517元 + 1,295,094元）
	// group1=总额 group2=单位 group3=加数表达式（至少一个 +）
	parenSumPattern = regexp.MustCompile(
		`([0-9][0-9,]*(?:\.[0-9]+)?)\s*(亿元|万元|元)\s*[（(]\s*([0-9][0-9,]*(?:\.[0-9]+)?(?:\s*[+＋]\s*[0-9][0-9,]*(?:\.[0-9]+)?)+)\s*[)）]`)

	// totalAssertPattern 合计断言：上述确定金额合计863,544.3元
	// group1=金额 group2=单位
	totalAssertPattern = regexp.MustCompile(
		`([\p{Han}A-Za-z、（）()]{0,24})(?:合计|总额|共计|总计|小计)(?:为|约|达)?\s*(?:人民币)?\s*([0-9][0-9,]*(?:\.[0-9]+)?)\s*(亿元|万元|元)`)

	// labeledAmountPattern 带标签金额：贷款本金800000元 / 案件受理费减半收取6,187元
	// group1=标签（汉字/字母/括号/顿号） group2=金额 group3=单位
	labeledAmountPattern = regexp.MustCompile(
		`([\p{Han}A-Za-z、（）()]{1,24})\s*[:：]?\s*(?:为|约|达|收取|合计)?\s*(?:人民币)?\s*([0-9][0-9,]*(?:\.[0-9]+)?)\s*(亿元|万元|元)`)

	// expandSumPattern 口诀式展开：合计863,544.3元，即800,000元加2,357.3元加55,000元加6,187元
	// group1=总额 group2=单位 group3=加数表达式（+／＋／加／、 连接，可带单位）
	expandSumPattern = regexp.MustCompile(
		`([0-9][0-9,]*(?:\.[0-9]+)?)\s*(亿元|万元|元)\s*[，,]\s*(?:即|也就是|亦即|[=＝])?\s*((?:[0-9][0-9,]*(?:\.[0-9]+)?\s*(?:亿元|万元|元)?\s*(?:[+＋]|加|、)\s*)+[0-9][0-9,]*(?:\.[0-9]+)?\s*(?:亿元|万元|元)?)`)

	// innerNumberPattern 从加数表达式里取数
	innerNumberPattern = regexp.MustCompile(`[0-9][0-9,]*(?:\.[0-9]+)?`)

	// derivedConstituentLabels 允许计入"合计"的构成项标签关键词
	derivedConstituentLabels = []string{
		"本金", "利息", "罚息", "复利", "律师代理费", "律师费",
		"案件受理费", "受理费", "诉讼费", "执行费",
		"评估费", "拍卖费", "保全费", "手续费", "违约金",
	}

	derivedLabelCanonical = []struct {
		Canonical string
		Aliases   []string
	}{
		{"本金", []string{"本金", "贷款本金", "借款本金", "债权本金", "本金余额", "积欠本金"}},
		{"利息", []string{"利息", "固定利息", "欠息", "应收利息", "应付利息"}},
		{"罚息", []string{"罚息"}},
		{"复利", []string{"复利"}},
		{"律师费", []string{"律师费", "律师代理费", "律师费用", "代理费"}},
		{"受理费", []string{"受理费", "案件受理费", "诉讼费"}},
		{"执行费", []string{"执行费", "执行申请费"}},
		{"评估费", []string{"评估费", "评估费用"}},
		{"拍卖费", []string{"拍卖费", "辅拍费", "拍卖佣金"}},
		{"保全费", []string{"保全费", "保全保险费"}},
		{"手续费", []string{"手续费"}},
		{"违约金", []string{"违约金"}},
	}
)

// canonicalDerivedLabels 把任意标签解析成统一口径集合（去重、稳定顺序）
func canonicalDerivedLabels(label string) []string {
	label = strings.TrimSpace(label)
	if label == pCommon.BlankString {
		return nil
	}

	out := make([]string, 0, 3)
	for _, item := range derivedLabelCanonical {
		for _, alias := range item.Aliases {
			if strings.Contains(label, alias) {
				out = append(out, item.Canonical)
				break
			}
		}
	}

	return pCommon.NormalizeStrings(out)
}

// 派生指标复算
func checkDerivedRecompute(req VerifyRequest) VerifyFinding {
	draft := req.Draft
	if strings.TrimSpace(draft) == "" {
		return VerifyFinding{Code: "derived_recompute", Detail: "报告为空", Fail: true}
	}

	checked := 0
	failures := make([]string, 0, derivedMaxDetail)

	// ---------------规则 A：括号求和 ---------------------
	for _, m := range parenSumPattern.FindAllStringSubmatch(draft, -1) {
		claimed, ok := parseDerivedAmount(m[1], m[2])
		if !ok {
			continue
		}

		sum := 0.0
		terms := innerNumberPattern.FindAllString(m[3], -1)
		for _, term := range terms {
			value, okTerm := parseDerivedAmount(term, m[2])
			if !okTerm {
				continue
			}
			sum += value
		}
		if len(terms) < 2 {
			continue
		}

		checked++
		if !derivedAmountClose(sum, claimed) {
			failures = append(failures, fmt.Sprintf("括号求和断言不自洽：%s = %s，加数求和为 %s",
				formatDerivedAmount(claimed), joinedTerms(terms, m[2]), formatDerivedAmount(sum)))
		}
	}

	// ---------------- 规则 B：段落合计------------------------
	for _, para := range strings.Split(draft, "\n\n") {
		if strings.TrimSpace(para) == "" {
			continue
		}

		// 处理"一个段落一个合计断言"的清晰场景:多断言段落口径不明，跳过而非误判
		assertions := derivedAssertionsOf(para)
		if len(assertions) != 1 {
			continue
		}
		assertion := assertions[0]

		constituents := derivedConstituentsOf(para, assertion)
		if len(constituents) < 2 {
			continue // 构成项不足,无法复算
		}

		sum := 0.0
		for _, value := range constituents {
			sum += value
		}

		checked++
		if !derivedAmountClose(sum, assertion.Amount) {
			failures = append(failures, fmt.Sprintf("段落合计不自洽：断言 %s，构成项求和 %s（差 %s）",
				formatDerivedAmount(assertion.Amount), formatDerivedAmount(sum), formatDerivedAmount(assertion.Amount-sum)))
		}
	}

	// --------------------- 规则 C：口诀式展开：("合计X元，即A+B+C")------------------
	for _, m := range expandSumPattern.FindAllStringSubmatch(draft, -1) {
		claimed, ok := parseDerivedAmount(m[1], m[2])
		if !ok && claimed <= 0 {
			continue
		}

		terms := innerNumberPattern.FindAllString(m[3], -1)
		if len(terms) < 2 {
			continue
		}

		sum := 0.0
		for _, term := range terms {
			if value, okTerm := parseDerivedAmount(term, m[2]); okTerm {
				sum += value
			}
		}
		checked++
		if !derivedAmountClose(sum, claimed) {
			failures = append(failures, fmt.Sprintf(
				"展开式求和断言不自洽：%s ≠ %s（加数求和 %s）",
				formatDerivedAmount(claimed), joinedTerms(terms, m[2]), formatDerivedAmount(sum)))
		}
	}

	switch {
	case len(failures) > 0:
		if len(failures) > derivedMaxDetail {
			failures = failures[:derivedMaxDetail]
		}
		return VerifyFinding{
			Code:   "derived_recompute",
			Detail: strings.Join(failures, "；"),
			Fail:   true,
		}
	case checked == 0:
		// 算不出
		return VerifyFinding{
			Code:   "derived_recompute",
			Detail: "未检出可复算的派生数值（缺构成项），本轮跳过",
			Passed: true,
		}
	default:
		return VerifyFinding{
			Code:   "derived_recompute",
			Detail: fmt.Sprintf("复算 %d 组派生数值，全部自洽（容差 0.5%%）", checked),
			Passed: true,
		}
	}
}

type derivedAssertion struct {
	Label  string  // 断言口径,如"债权本金及利息"、"可计算基础债务金额"
	Amount float64 // 断言金额
	Start  int
	End    int
}

func derivedAssertionsOf(para string) []derivedAssertion {
	matches := totalAssertPattern.FindAllStringSubmatchIndex(para, -1)
	out := make([]derivedAssertion, 0, len(matches))
	for _, m := range matches {
		value, ok := parseDerivedAmount(para[m[4]:m[5]], para[m[6]:m[7]])
		if !ok || value <= 0 {
			continue
		}

		out = append(out, derivedAssertion{
			Label:  strings.TrimSpace(para[m[2]:m[3]]),
			Amount: value,
			Start:  m[0],
			End:    m[1],
		})
	}

	return out
}

// derivedConstituentsOf 按"断言口径"收集构成项金额
// 规则：
//  1. 断言标签里出现哪些构成项关键词（本金/利息/罚息/…）就只收哪些；
//     标签里一个都没有（如"上述确定金额合计"）→ 不收窄，收全部白名单构成项；
//  2. 跳过断言自身的数字（"…本金及利息合计802,357.3元"里的 802,357.3）；
//  3. 优先取"断言之前"出现的构成项；不足 2 项时退回"断言之后、同一句内"的
//     （形如 合计X（本金A+利息B+…））。
func derivedConstituentsOf(para string, assertion derivedAssertion) []float64 {
	tokens := canonicalDerivedLabels(assertion.Label)

	type candidate struct {
		pos   int
		value float64
	}

	before := make([]candidate, 0, 8)
	after := make([]candidate, 0, 8)
	seen := make(map[int]bool, 8)

	for _, m := range labeledAmountPattern.FindAllStringSubmatchIndex(para, -1) {
		// 断言自带的数字不算构成项
		if m[0] >= assertion.Start && m[1] <= assertion.End {
			continue
		}

		label := para[m[2]:m[3]]
		if !isDerivedConstituent(label) {
			continue
		}
		if !derivedLabelMatches(label, tokens) {
			continue // 口径不符：如断言只要本金/利息时的"律师费"
		}

		numberStart := m[4]
		if seen[numberStart] {
			continue
		}

		value, ok := parseDerivedAmount(para[m[4]:m[5]], para[m[6]:m[7]])
		if !ok || value <= 0 {
			continue
		}

		seen[numberStart] = true
		if m[0] < assertion.Start {
			before = append(before, candidate{pos: m[0], value: value})
		} else {
			after = append(after, candidate{pos: m[0], value: value})
		}
	}

	picked := before
	if len(picked) < 2 && len(after) >= 2 {
		// 只在"断言之后的第一句"内取，避免把后文无关数字算进来
		limit := assertion.End
		if idx := strings.IndexAny(para[assertion.End:], "。\n"); idx >= 0 {
			limit = assertion.End + idx
		}

		inSentence := make([]candidate, 0, len(after))
		for _, c := range after {
			if c.pos <= limit {
				inSentence = append(inSentence, c)
			}
		}

		if len(inSentence) >= 2 {
			picked = inSentence
		} else {
			picked = after
		}
	}

	values := make([]float64, 0, len(picked))
	for _, c := range picked {
		values = append(values, c.value)
	}

	return values
}

func derivedLabelMatches(label string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}

	labelTokens := canonicalDerivedLabels(label)
	for _, labelToken := range labelTokens {
		for _, token := range tokens {
			if labelToken == token {
				return true
			}
		}
	}

	return false
}

// 判断标签是否是"构成项"
// - "上述确定金额合计" -> false (合计断言本身)
// - "利息、罚息、复利合计" -> true(带明确构成语义,即使写了合计)
func isDerivedConstituent(label string) bool {
	label = strings.ToLower(label)
	if label == "" {
		return false
	}

	isTotal := false
	for _, token := range derivedConstituentLabels {
		if strings.Contains(label, token) {
			isTotal = true
			break
		}
	}

	isConstituent := false
	for _, token := range derivedConstituentLabels {
		if strings.Contains(label, token) {
			isConstituent = true
			break
		}
	}

	switch {
	case isConstituent:
		return true
	case isTotal:
		return false
	default:
		return false
	}
}

// 将科学计算数值转换成 从个位数开始的完整数值
func parseDerivedAmount(number, unit string) (float64, bool) {
	number = strings.ReplaceAll(strings.TrimSpace(number), ",", "")
	value, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0, false
	}

	switch strings.TrimSpace(unit) {
	case "亿元":
		value *= 100000000
	case "万元":
		value *= 10000
	}

	return value, true
}

// 容差比对:绝对值 1 元/ 或相对 0.5%
func derivedAmountClose(left, right float64) bool {
	diff := math.Abs(left - right)
	if diff <= derivedToleranceAbs {
		return true
	}

	base := math.Max(math.Abs(left), math.Abs(right))
	return base > 0 && diff/base < derivedToleranceRatio
}

func formatDerivedAmount(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64) + " 元"
}

func joinedTerms(terms []string, unit string) string {
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		if value, ok := parseDerivedAmount(t, unit); ok {
			parts = append(parts, formatDerivedAmount(value))
			continue
		}

		parts = append(parts, t)
	}

	return strings.Join(parts, " + ")
}
