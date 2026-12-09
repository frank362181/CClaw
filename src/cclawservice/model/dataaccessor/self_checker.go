/**
* 数据库对关键表、列、索引进行自检的函数
* 用于在系统启动时
**/

package dataaccessor

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
	exception2 "my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/model/dataobject"
)

var orchestratorModels = []any{
	&dataobject.TPlan{},
	&dataobject.TPlanTask{},
	&dataobject.TPlanGap{},
	&dataobject.TArtifact{},
	&dataobject.TApproval{},
	&dataobject.TNegotiationProbe{},
	&dataobject.TIntentionDecision{},
	&dataobject.TExportTask{},
}

// orchestratorUpsertKey 描述各表 upsert 所依赖的唯一键
var orchestratorUpsertKey = []struct {
	Table   string
	Columns []string
}{
	{"t_plan", []string{"neg_id", "session_id", "turn_id"}},                               // orchestrator_accessor.SavePlan
	{"t_plan_task", []string{"turn_id", "task_id"}},                                       // orchestrator_accessor.UpsertTask
	{"t_approval", []string{"turn_id", "kind", "attempt", "tool", "rule", "path_digest"}}, // observability_accessor.SaveApproval
	{"t_intention_decision", []string{"neg_id", "turn_id", "attempt"}},                    // orchestrator_accessor.SaveDecision
	{"t_export_task", []string{"task_id"}},
}

func (db *OrchestratorAccessor) CheckSchema() error {
	schema, err := db.expectedSchema()
	if err != nil {
		return exception2.DatabaseExecErrEx2("orchestrator schema: derive expected columns failed:%s", err.Error())
	}
	problems := make([]string, 0, 8)

	for table, expectCols := range schema {
		existing := make([]string, 0, 16)
		query := fmt.Sprintf("select name from pragma_table_info(%s)", quoteSQLiteName(table))
		if err := db.gormDb.Raw(query).Scan(&existing).Error; err != nil {
			problems = append(problems, fmt.Sprintf("%s: 读取结构失败(%v)", table, err))
			continue
		}
		if len(existing) == 0 {
			problems = append(problems, table+": 表不存在")
			continue
		}

		have := make(map[string]struct{}, len(existing))
		for _, col := range existing {
			have[strings.ToLower(col)] = struct{}{} //有时候主键是ID,归一化
		}

		miss := make([]string, 0, 4)
		for _, col := range expectCols {
			if _, ok := have[strings.ToLower(col)]; !ok {
				miss = append(miss, col)
			}
		}
		if len(miss) > 0 {
			problems = append(problems, fmt.Sprintf("%s: 缺列 %s", table, strings.Join(miss, ",")))
		}
	}

	for _, key := range orchestratorUpsertKey {
		ok, err := db.hasUniqueKey(key.Table, key.Columns)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: 唯一键检查失败(%v)", key.Table, err))
			continue
		}
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: 缺唯一约束 (%s)",
				key.Table, strings.Join(key.Columns, ",")))
		}
	}

	if len(problems) == 0 {
		return nil
	}

	return exception2.DatabaseExecErrEx2("orchestrator schema mismatch: %s", strings.Join(problems, "; "))
}

// hasUniqueKey 判断 table 上是否存在“列组合恰好等于 cols”的唯一索引（顺序无关）。
// 这是 ON CONFLICT(cols) 能成立的充要条件，比匹配索引名更贴近真实约束。
func (db *OrchestratorAccessor) hasUniqueKey(table string, cols []string) (bool, error) {
	indexes := make([]string, 0, 8)
	listQuery := fmt.Sprintf(`select name from pragma_index_list(%s) where "unique" = 1`,
		quoteSQLiteName(table))
	if err := db.gormDb.Raw(listQuery).Scan(&indexes).Error; err != nil {
		return false, err
	}

	want := make(map[string]struct{}, len(cols))
	for _, col := range cols {
		want[strings.ToLower(col)] = struct{}{}
	}

	for _, index := range indexes {
		got := make([]string, 0, 8)
		infoQuery := fmt.Sprintf("select name from pragma_index_info(%s) order by seqno",
			quoteSQLiteName(index))
		if err := db.gormDb.Raw(infoQuery).Scan(&got).Error; err != nil {
			return false, err
		}
		if len(got) != len(want) {
			continue
		}

		matched := true
		for _, col := range got {
			if _, ok := want[strings.ToLower(col)]; !ok {
				matched = false
				break
			}
		}
		if matched {
			return true, nil
		}
	}

	return false, nil
}

// quoteSQLiteName 把标识符包成 SQLite 单引号字符串字面量
// pragma_table_info / pragma_index_list / pragma_index_info 是表值函数，
// 参数必须是字符串字面量，不能使用绑定参数。
func quoteSQLiteName(name string) string {
	return "'" + strings.ReplaceAll(name, "'", "''") + "'"
}

// expectedSchema 推导 "表名 -> 期望列"
func (db *OrchestratorAccessor) expectedSchema() (map[string][]string, error) {
	out := make(map[string][]string, len(orchestratorModels))

	for _, model := range orchestratorModels {
		stmt := &gorm.Statement{DB: db.gormDb}
		if err := stmt.Parse(model); err != nil {
			return nil, fmt.Errorf("parse model %T: %w", model, err)
		}
		out[stmt.Schema.Table] = stmt.Schema.DBNames
	}

	return out, nil
}
