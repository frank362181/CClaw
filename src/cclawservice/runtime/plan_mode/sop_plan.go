/**
* 声明式 SOP -> 可执行计划
* 声明式的SOP唯一来源为 SKILL.md,设计与执行相分离
*
* 本文件是业务声明 -> 执行器 之间的唯一翻译器
*
* 目的:
*   - 把hCommon.SkillSOPStep 展开成Plan:拆解任务、算深度与波次、估预算、渲染、校验模版引用
*	  0 LLM < 1 ms
**/

package plan_mode

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	bizCommon "my.favorite/cclawservice/biz/common"
	hCommon "my.favorite/cclawservice/harness/common"
	chatCommon "my.favorite/cclawservice/runtime/common"
	"my.favorite/cclawservice/runtime/cost"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/common/hash"
)

// BuildPlanTargetGap 未命中 / 未执行目标 -> 计划缺口
func BuildPlanTargetGap(targets []chatCommon.PlanTarget) []chatCommon.Gap {
	gaps := make([]chatCommon.Gap, 0, len(targets))
	index := 0
	for _, t := range targets {
		name := strings.TrimSpace(t.Name)
		if name == pCommon.BlankString || t.Primary {
			continue
		}

		index++
		reason := strings.TrimSpace(t.Reason)
		code := fmt.Sprintf("target_missing:%d:%s", index, hash.Sha1Sum(name, 4))
		if t.Found {
			code = fmt.Sprintf("target_skipped:%d:%s", index, hash.Sha1Sum(name, 4))
			if reason == pCommon.BlankString {
				reason = "材料已找到,本轮不执行"
			}
		} else if reason == pCommon.BlankString {
			reason = "未找到材料目录"
		}

		gaps = append(gaps, chatCommon.Gap{
			Code:     code,
			Section:  "target",
			Detail:   name + ": " + reason,
			Severity: chatCommon.SeverityWarning,
		})
	}

	return gaps
}

func ToPlanTargets(targets []NegotiationTarget) []chatCommon.PlanTarget {
	if len(targets) == 0 {
		return nil
	}

	out := make([]chatCommon.PlanTarget, 0, len(targets))
	for _, t := range targets {
		reason := t.Reason
		switch {
		case t.Found && t.Primary:
			reason = "找到材料目录,待执行"
		case t.Found && !t.Primary:
			reason = "找到材料目录,非主目录,跳过,待下一轮执行"
		case !t.Found:
			reason = "未找到材料"
		}

		out = append(out, chatCommon.PlanTarget{
			Name:       t.Name,
			ProjectDir: t.ProjectDir,
			Found:      t.Found,
			Primary:    t.Primary,
			Reason:     reason,
		})
	}

	return out
}

// 模版引用:${spec.archive_no} / ${parsed_context.path}
var templateRefPattern = regexp.MustCompile(`\$\{([a-zA-Z0-9_]+)\.([a-zA-Z0-9_]+)}`)

// BuildPlanFromSkillSOPOutline 把SKILL.md的SOP outline展开成可执行的计划
func BuildPlanFromSkillSOPOutline(skillId string, sopSteps []hCommon.SkillSOPStep, spec bizCommon.ISpec, args chatCommon.PlanArguments) (chatCommon.Plan, error) {
	args = args.Normalize()

	// 0.工具集是L3的唯一依据;没有传的话就返回错误
	if len(args.KnownTools) == 0 {
		for _, step := range sopSteps {
			if strings.EqualFold(strings.TrimSpace(step.Kind), hCommon.SOPStepKindTool) {
				return chatCommon.Plan{}, fmt.Errorf("plan invalid:KnownTools no registry,can not verify")
			}
		}
	}

	// 1. 结构校验
	if issues := ValidateNPAOutline(sopSteps, args.KnownTools); len(issues) > 0 {
		parts := make([]string, 0, len(issues))
		for _, issue := range issues {
			parts = append(parts, issue.String())
		}

		return chatCommon.Plan{}, fmt.Errorf("plan invalid:%s", strings.Join(parts, ","))
	}

	// 2.逐步转换
	tasks := make([]chatCommon.PlanTask, 0, len(sopSteps))
	conditional := 0

	for _, step := range sopSteps {
		kind := getPlanTaskByStepKind(step.Kind)
		when := strings.TrimSpace(step.When)

		planTask := chatCommon.PlanTask{
			ID:          strings.TrimSpace(step.ID),
			Kind:        kind,
			Title:       strings.TrimSpace(step.Title),
			Action:      getActionFromSkillSOP(kind, step),
			Needs:       append([]string(nil), step.Needs...),
			Produces:    strings.TrimSpace(step.Produces),
			Args:        buildArgs(step.Args, spec),
			Checks:      append([]string(nil), step.Checks...),
			Gate:        strings.TrimSpace(step.Gate),
			Policy:      strings.TrimSpace(step.Policy),
			Contract:    getContractFromSkillSOP(step),
			When:        when,
			Conditional: when != pCommon.BlankString,
			MaxTries:    getMaxTries(kind, step.MaxTries),
			OnFail:      normalizeOnFail(step.OnFail),
			MaxRounds:   normalizeRepairRounds(kind, step.MaxRounds),
		}

		if planTask.Conditional {
			conditional++
		}

		// kind = llm
		if kind == chatCommon.PlanTaskLLM && len(step.Sections) > 0 {
			tasks = append(tasks, expandSections(planTask, step.Sections, args)...)
			if merged, ok := buildMergeTasks(step); ok {
				tasks = append(tasks, merged)
			}
			continue
		}

		tasks = append(tasks, planTask)
	}

	if len(tasks) > args.MaxTasks {
		return chatCommon.Plan{}, fmt.Errorf("plan invalid:task number %d overflow the limit %d", len(tasks), args.MaxTasks)
	}

	// 4. 深度与波次
	if err := assignDepth(tasks); err != nil {
		return chatCommon.Plan{}, err
	}

	plan := chatCommon.Plan{SkillID: skillId, Tasks: tasks, Conditional: conditional}
	plan.Waves = getWaves(tasks)

	// 5. 模版引用校验(拼错产物名 -> 构建期就报错)
	if err := validateTemplate(tasks); err != nil {
		return chatCommon.Plan{}, err
	}

	// 6. 预算估算
	plan.PlanPayload = estimatePlanPayload(skillId, tasks, plan.Waves, args)

	return plan, nil
}

// ======================== private functions & methods ========================

func getActionFromSkillSOP(kind chatCommon.PlanTaskKind, step hCommon.SkillSOPStep) string {
	switch kind {
	case chatCommon.PlanTaskTool:
		return strings.TrimSpace(step.Tool)
	case chatCommon.PlanTaskLLM:
		if role := strings.TrimSpace(step.Role); role != pCommon.BlankString {
			return role
		}
		return "analyst"
	case chatCommon.PlanTaskCheck:
		return "check"
	default:
		return pCommon.BlankString
	}
}

func getPlanTaskByStepKind(kind string) chatCommon.PlanTaskKind {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case hCommon.SOPStepKindTool:
		return chatCommon.PlanTaskTool
	case hCommon.SOPStepKindLLM:
		return chatCommon.PlanTaskLLM
	case hCommon.SOPStepKindCheck:
		return chatCommon.PlanTaskCheck
	default:
		return 0
	}
}

func getContractFromSkillSOP(sopStep hCommon.SkillSOPStep) hCommon.SOPStepContract {
	if sopStep.Contract == nil {
		return hCommon.SOPStepContract{}
	}

	return *sopStep.Contract
}

// 工具步允许重试(SOP 契约):最多 2 次;LLM /check 一次为佳
func getMaxTries(kind chatCommon.PlanTaskKind, maxTries int) int {
	if maxTries > 0 {
		return maxTries
	}
	switch kind {
	case chatCommon.PlanTaskTool:
		return 2
	case chatCommon.PlanTaskLLM:
		return 2 // 至少重试 1 次,超时/限流/5XX 在长文本很常见
	default:
		return 1
	}
}

func getWaves(tasks []chatCommon.PlanTask) int {
	waves := 0
	for _, task := range tasks {
		// 条件任务占也占一个波次:它可能在运行期被激活
		if task.Depth+1 > waves {
			waves = task.Depth + 1
		}
	}
	return waves
}

// 构建已知的 ${spec.*};${artifact.field}留给运行期
func buildArgs(args hCommon.SOPStepArgs, spec bizCommon.ISpec) map[string]string {
	if len(args) == 0 {
		return nil
	}

	fields := spec.Fields()
	out := make(map[string]string, len(args))
	for key, arg := range args {
		out[key] = buildSpecTemplate(arg, fields)
	}

	return out
}

func buildSpecTemplate(template string, fields map[string]string) string {
	return templateRefPattern.ReplaceAllStringFunc(template, func(match string) string {
		parts := templateRefPattern.FindStringSubmatch(match)
		if len(parts) != 3 || parts[1] != "spec" {
			return match // 非spec引用:原样保留,留给运行期
		}

		if value, ok := fields[parts[2]]; ok {
			return value
		}

		return match
	})
}

/** 为了"声明了 sections的产物"生成确定性的拼接任务
*
* merge:此章节必须按照声明顺序拼接,这是SOP确定性折叠 -- 若交给LLM会引入不确定性,
* 会让"最后一节顺带产出计划不可读、不可断点"
**/
func buildMergeTasks(step hCommon.SkillSOPStep) (chatCommon.PlanTask, bool) {
	parentID := strings.TrimSpace(step.ID)
	produces := strings.TrimSpace(step.Produces)
	if produces == pCommon.BlankString {
		return chatCommon.PlanTask{}, false
	}

	needs := make([]string, 0, len(step.Sections))
	for _, section := range step.Sections {
		name := strings.TrimSpace(section)
		if name != pCommon.BlankString {
			needs = append(needs, produces+"#"+name)
		}
	}

	merged := chatCommon.PlanTask{
		ID:       parentID + chatCommon.MergeTaskIDSuffix,
		ParentID: parentID,
		Title:    getMergeTaskTitle(step.Title),
		Kind:     chatCommon.PlanTaskMerge,
		Action:   produces,
		Needs:    needs,
		Produces: produces,
		MaxTries: 1,
	}

	// 继承原来步骤的门禁策略
	merged.Gate = strings.TrimSpace(step.Gate)
	merged.Policy = strings.TrimSpace(step.Policy)
	merged.OnFail = normalizeOnFail(step.OnFail)
	merged.MaxRounds = normalizeRepairRounds(chatCommon.PlanTaskMerge, step.MaxRounds)

	return merged, true
}

var sectionAggregatorSections = map[string]bool{
	"conclusion": true,
}

// getMergeTaskTitle 汇总任务的展示名:父步骤没有title时返回空,交由 GetTaskLabel 逐级回退
func getMergeTaskTitle(parentTitle string) string {
	title := strings.TrimSpace(parentTitle)
	if title == pCommon.BlankString {
		return pCommon.BlankString
	}

	return title + "（汇总）"
}

/** 把kind==llm的步骤按章节展开
*
* 每个章节任务:
*	- ID=<step>#<section>,便于修复回路
*	- Produces=<step.produces>#<section>:章节产物独立存放
*	- 串行模式下额外依赖上一章节的产物,保证"结论能引用前文"
**/
func expandSections(planTask chatCommon.PlanTask, sections []string, planArgs chatCommon.PlanArguments) []chatCommon.PlanTask {
	expanded := make([]chatCommon.PlanTask, 0, len(sections))
	previous := make([]string, 0, len(sections))

	for _, section := range sections {
		name := strings.TrimSpace(section)
		if name == pCommon.BlankString {
			continue
		}

		child := planTask
		child.ID = planTask.ID + "#" + name
		child.ParentID = planTask.ID
		child.Section = name
		child.Produces = planTask.Produces + "#" + name
		child.Needs = append([]string(nil), planTask.Needs...)

		switch {
		case planArgs.SequentialSections && len(previous) > 0:
			child.Needs = append(child.Needs, planTask.Produces+"#"+previous[len(previous)-1])
		case !planArgs.SequentialSections && sectionAggregatorSections[strings.ToLower(name)]:
			for _, prev := range previous {
				child.Needs = append(child.Needs, planTask.Produces+"#"+prev)
			}
		}

		expanded = append(expanded, child)
		previous = append(previous, name)
	}

	return expanded
}

/**
* 计算每个任务的深度:Depth=1+max(依赖产物的可调度者深度)
* 用拓扑DFS而非"顺序扫描 + lastProducer":后者要求生产者一定要声明在消费者之前
**/
func assignDepth(tasks []chatCommon.PlanTask) error {
	producers := make(map[string]int, len(tasks))
	for idx := range tasks {
		if tasks[idx].Conditional {
			continue // 条件任务不参与拓扑
		}

		if name := strings.TrimSpace(tasks[idx].Produces); name != pCommon.BlankString {
			producers[name] = idx // 同名产物后来者覆盖
		}
	}

	depths := make([]int, len(tasks))
	states := make([]uint8, len(tasks)) // 0 未访问 1 访问中 2 完成

	var visit func(idx int) (int, error)
	visit = func(idx int) (depth int, err error) {
		switch states[idx] {
		case 2:
			return depths[idx], nil
		case 1:
			return 0, fmt.Errorf("plan invalid:cycle detected at task %s", tasks[idx].ID)
		}

		states[idx] = 1
		depths[idx] = 0

		for _, need := range tasks[idx].Needs {
			producerIdx, ok := producers[strings.TrimSpace(need)]
			if !ok || producerIdx == idx {
				continue // 未被任何可调度任务产出或自依赖:跳过
			}

			producerDepth, err := visit(producerIdx)
			if err != nil {
				return 0, err
			}

			// 注意比较 producerDepth+1:若只写 producerDepth > depths[idx],
			// 当生产者深度为 0 时 0 > 0 不成立 -> 整条链的深度全塌成 0(波次/预算跟着错)。
			if producerDepth+1 > depths[idx] {
				depths[idx] = producerDepth + 1
			}
		}

		states[idx] = 2 // 完成标记
		return depths[idx], nil
	}

	for idx := range tasks {
		if tasks[idx].Conditional {
			continue
		}

		if _, err := visit(idx); err != nil {
			return err
		}

		tasks[idx].Depth = depths[idx]
	}

	// 第二阶段:条件任务的深度 = 它依赖的门禁所需任务的深度 + 1
	// when:gate_failed(x)的语义是"X"这个门禁失败后才轮到它
	for idx := range tasks {
		if !tasks[idx].Conditional {
			continue
		}

		gate := parseGateFailedOf(tasks[idx].When)
		base := 0
		for j := range tasks {
			if tasks[j].Conditional || tasks[j].Gate != gate {
				continue
			}

			if tasks[j].Depth+1 > base {
				base = tasks[j].Depth + 1
			}
		}

		tasks[idx].Depth = base
	}

	// 第三阶段:条件任务会在运行**重产**某个已有产物,此时依赖该产物的下游须整体以后一波,
	// 否则:
	// - 与条件任务同波并发, extract可能读到未OCR的旧产物
	// - 条件补读完成后下游已是 succeeded,turnToolTask幂等短路->永不重算
	reproduced := make(map[string]int, len(tasks))
	for idx := range tasks {
		if !tasks[idx].Conditional {
			continue
		}

		name := strings.TrimSpace(tasks[idx].Produces)
		if name == pCommon.BlankString {
			continue
		}
		if depth, ok := reproduced[name]; !ok || tasks[idx].Depth > depth {
			reproduced[name] = tasks[idx].Depth
		}
	}

	if len(reproduced) > 0 {
		for changed := true; changed; {
			changed = false
			for idx := range tasks {
				if tasks[idx].Conditional {
					continue
				}

				bump := -1
				for _, need := range tasks[idx].Needs {
					if depth, ok := reproduced[strings.TrimSpace(need)]; ok && depth+1 > bump {
						bump = depth + 1
					}
				}

				if bump > tasks[idx].Depth {
					tasks[idx].Depth = bump
					changed = true
				}
			}
		}
	}

	return nil
}

func parseGateFailedOf(when string) string {
	expr := strings.TrimSpace(when)
	if !strings.HasPrefix(expr, "gate_failed(") || !strings.HasSuffix(expr, ")") {
		return pCommon.BlankString
	}

	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(expr, "gate_failed("), ")"))
}

// 校验剩余的${artifact.field}引用都能被本计划产出
// 拼接产物名时最常见的故障,必须在构建期拦截
func validateTemplate(planTasks []chatCommon.PlanTask) error {
	produced := make(map[string]struct{}, len(planTasks))
	for _, planTask := range planTasks {
		if name := planTask.Produces; name != pCommon.BlankString {
			produced[name] = struct{}{}
		}
	}

	missing := make([]string, 0, 4)
	for _, planTask := range planTasks {
		for key, value := range planTask.Args {
			for _, parts := range templateRefPattern.FindAllStringSubmatch(value, -1) {
				name := parts[1]
				if name == "spec" {
					continue
				}

				if _, ok := produced[name]; !ok {
					missing = append(missing, fmt.Sprintf("%s.args.%s -> ${%s.%s}", planTask.ID, key, name, parts[2]))
				}
			}
		}
	}

	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("plan invalid:referred the outcomes not produced:%s", strings.Join(missing, ","))
	}

	return nil
}

// token 估算口径（仅用于审批界面/预算播报，不参与真实计费）
//
//	planTaskEstimateLLMTokens  —— 单段 compose 的输入侧估算（≈ 6K 中文字符）
//	planTaskEstimateToolTokens —— 单次工具回执的估算上限（与工具层回执上限一致）
const (
	planTaskEstimateLLMTokens  = 2000
	planTaskEstimateToolTokens = 8 * 1024
)

func estimatePlanPayload(skillId string, planTasks []chatCommon.PlanTask, waves int, planArgs chatCommon.PlanArguments) cost.PlanPayload {
	workPayload := cost.PlanPayload{
		TaskCount: len(planTasks),
		WaveCount: waves,

		// 本次估算基于多少材料/多少字节
		MaterialFiles: planArgs.ScaleSnapshot.Files,
		MaterialBytes: planArgs.ScaleSnapshot.Bytes,
	}
	tokens := int64(0)

	for _, planTask := range planTasks {
		ocrFactor := 1.0
		if ocrEnabled(planTask) {
			ocrFactor = planOCRFactor
		}

		switch planTask.Kind {
		case chatCommon.PlanTaskLLM:
			tokens += int64(planTaskEstimateLLMTokens)
			if planTask.Section != pCommon.BlankString {
				tokens += int64(len(planTask.Section))
			}
		case chatCommon.PlanTaskTool:
			tokens += int64(planTaskEstimateToolTokens * ocrFactor)
		case chatCommon.PlanTaskMerge, chatCommon.PlanTaskCheck:
			//
		}
	}

	tokens += cost.EstimateMaterialsToken(planArgs.ScaleSnapshot, planArgs.ScaleSnapshot.MaterialTokensPerFile, planArgs.ScaleSnapshot.MaterialTokensCapacity)
	workPayload.EstTokens = tokens
	plan := chatCommon.Plan{SkillID: skillId, Tasks: planTasks, Waves: waves}
	latency := estimatePlanLatency(plan, planArgs.Content, planArgs.ScaleSnapshot)
	workPayload.EstLatency = time.Duration(latency.P50Ms) * time.Millisecond
	workPayload.EstLatencyMs = latency.P50Ms
	workPayload.EstLatencyP90Ms = latency.P90Ms

	return workPayload
}

func normalizeOnFail(onFail string) string {
	switch strings.ToLower(strings.TrimSpace(onFail)) {
	case "abort":
		return "abort"
	case "repair", pCommon.BlankString:
		return "repair"
	default:
		return "repair"
	}
}

// 上限次数为 3，防止烧钱
func normalizeRepairRounds(kind chatCommon.PlanTaskKind, rounds int) int {
	if kind != chatCommon.PlanTaskLLM && kind != chatCommon.PlanTaskCheck {
		return 0
	}

	if rounds <= 0 {
		return 2
	}

	if rounds > 3 {
		return 3
	}

	return rounds
}
