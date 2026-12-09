/**
* 观测明细到处的异步任务服务
*
* 设计要点:
* - HTTP 只负责"建任务 / 查进度 / 下载 / 取消",导出本身在后台daemon里跑
* - 进度基于"总行数(count) + 已写行数",对UI时单调递增的百分比
* - 分页读(id游标),每批之间让出链接,避免阻
* - 任务与文件都带TTL,过期由 daemon,不会无限堆积
*
**/

package service

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory/metrics"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/dataobject"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/database/core"
	exception2 "my.favorite/platformutility/exception"
	"my.favorite/platformutility/logging"
	baseService "my.favorite/platformutility/webbase/middleware/service"
)

const (
	exportDirName         = "export"       // 导出文件所在的目录
	exportTaskTTL         = 24 * time.Hour // 任务与文件的保留期
	exportCleanInterval   = 1 * time.Hour
	exportMaxActiveUser   = 1 // 每用户同时最多任务个数
	exportMaxActiveGlobal = 4 // 全局最多提供的任务数

	exportProgressScale = 100

	defaultPageSize = 100 // 每页默认的记录条数

	// 复用已经完成的任务时,距过期时间必须有足够的时间
	exportReuseMinRemaining     = 30 * time.Minute
	exportReuseWindowsTolerance = 5 * time.Minute // 允许的时间偏差
)

type ExportTaskStatus string

const (
	ExportTaskStatusQueued      ExportTaskStatus = "queued"
	ExportTaskStatusRunning     ExportTaskStatus = "running"
	ExportTaskStatusDone        ExportTaskStatus = "done"
	ExportTaskStatusFailed      ExportTaskStatus = "failed"
	ExportTaskStatusCanceling   ExportTaskStatus = "cancelling"
	ExportTaskStatusCancelled   ExportTaskStatus = "cancelled"
	ExportTaskStatusInterrupted ExportTaskStatus = "interrupted" // 服务重启导致的任务中断
	ExportTaskStatusExpired     ExportTaskStatus = "expired"
)

type StageType string

const (
	StageQueued     StageType = "queued"
	StageProbing    StageType = "probing"
	StageCounting   StageType = "counting"
	StageApproving  StageType = "approving"
	StageWriting    StageType = "writing"
	StageFinalizing StageType = "finalizing"
)

type ExportStartInput struct {
	ComCode string // 表示所属的公司
	Owner   string
	TurnId  string
	Kind    string
	From    int64
	To      int64
	MaxRows int64
}

// ExportTask 一个任务的对外输出视图
type ExportTask struct {
	ComCode   string           `json:"com_code"`
	TaskID    string           `json:"taskId"`
	Owner     string           `json:"owner"`
	TurnID    string           `json:"turnId"`
	Kind      string           `json:"kind"`
	From      int64            `json:"from"`
	To        int64            `json:"to"`
	MaxRows   int64            `json:"maxRows"`
	Status    ExportTaskStatus `json:"status"`
	Stage     StageType        `json:"stage"`    // counting / probing / approving / finalizing
	Progress  int              `json:"progress"` // 0 -- 100
	TotalRows int64            `json:"totalRows"`
	Written   int64            `json:"written"`
	Bytes     int64            `json:"bytes"`
	Truncated bool             `json:"truncated"`
	FileName  string           `json:"fileName"`
	Error     string           `json:"error,omitempty"`

	CreatedAt  int64 `json:"createdAt"`
	UpdatedAt  int64 `json:"updatedAt"`
	FinishedAt int64 `json:"finishedAt"`

	cancel context.CancelFunc
	file   string
}

// ExportService 导出任务管理器
type ExportService struct {
	baseService.BaseService

	lock  sync.RWMutex
	tasks map[string]*ExportTask

	//observatoryService *ObservabilityService
	dataAccessor dataaccessor.IObservabilityAccessor
}

var exportService = pCommon.GetSingleton(func() *ExportService {
	return &ExportService{
		tasks:        make(map[string]*ExportTask),
		dataAccessor: nil,
	}
}).Instance()

func GetExportService(db core.IBaseDatabase /*svc *ObservabilityService*/) (*ExportService, error) {
	if db == nil {
		return nil, exception2.ParameterEmptyErrorEx2("observability database: invalid parameter")
	}

	exportService.dataAccessor, _ = dataaccessor.GetObservabilityAccessor(db)
	return exportService, nil
}

// Start 新建任务并异步执行
func (svc *ExportService) Start(input ExportStartInput) (*ExportTask, error) {
	if svc.dataAccessor == nil {
		return nil, exception.RuntimeKind.Newf("export service: observability data accessor not initialized")
	}

	if strings.TrimSpace(input.TurnId) == pCommon.BlankString {
		return nil, exception2.ParameterEmptyErrorEx("export service: turnId is required")
	}

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	task := &ExportTask{
		ComCode: input.ComCode,
		TaskID:  pCommon.GenerateUUID(),
		Owner:   input.Owner,
		TurnID:  input.TurnId,
		Kind:    input.Kind,
		From:    input.From,
		To:      input.To,
		MaxRows: input.MaxRows,

		Status:    ExportTaskStatusQueued,
		Stage:     StageQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}

	exportDir, err := pCommon.ResolvePath(exportDirName, pCommon.GetExecutableDir())
	if err != nil {
		return nil, exception.RuntimeKind.New(err.Error())
	}

	if err = pCommon.CreateDir(exportDir); err != nil {
		return nil, exception.RuntimeKind.New(err.Error())
	}
	task.FileName = fmt.Sprintf("diagnostic_%s_%s_%d.csv", task.TurnID, task.Kind, task.CreatedAt)
	task.file = pCommon.ResolveRealPath(filepath.Join(exportDir, task.FileName))

	// 同一turn已有活跃的导出任务 -> 复用,避免重复导出
	svc.lock.Lock()
	if existing := svc.getReusableLocked(task); existing != nil {
		snapshot := svc.snapshotLocked(existing)
		kind := task.Kind
		svc.lock.Unlock()

		metrics.GetMetricsRepo().
			Counter("export_task_reused_total", metrics.Labels{"kind": kind}).
			Inc()

		return snapshot, nil
	}

	if err := svc.checkQuotaLocked(task.Owner); err != nil {
		svc.lock.Unlock()
		return nil, err
	}
	svc.tasks[task.TaskID] = task
	svc.lock.Unlock()

	svc.persist(task) // 导出任务落库

	// 后台的请求,不随http请求结束而结束
	if err := concurrency.GetTaskManager().Daemon(concurrency.RoutineSpec{
		Name:  "diagnostic-export-task-" + task.TaskID,
		Panic: concurrency.RecoverPanic,
		Fn: func(ctx context.Context) error {
			return svc.run(ctx, task)
		},
	}); err != nil {
		svc.finish(task, ExportTaskStatusFailed, err.Error())
		return nil, exception.RuntimeKind.Newf("export service: start worker failed: %s", err.Error())
	}

	return svc.snapshot(task), nil
}

func (svc *ExportService) Status(comCode, owner, taskId string) (*ExportTask, error) {
	svc.lock.RLock()
	task, ok := svc.tasks[taskId]
	svc.lock.RUnlock()

	if !ok {
		return nil, exception2.UnMatchErrorEx2("export service: task not found: %s", taskId)
	}

	if task.Owner != owner || task.ComCode != comCode {
		return nil, exception2.UnMatchErrorEx2("export service: task owner is %s, but %s", task.Owner, owner)
	}

	return svc.snapshot(task), nil
}

// Restore : 启动期恢复:1.已完成未过期的任务重新如内存
// 2. 未完成的残留任务标记为interrupted并清理半成品文件
func (svc *ExportService) Restore() {
	if svc.dataAccessor == nil {
		return
	}

	deadLine := pCommon.GetDatetimeUtilityInstance().GetNow().Add(-exportTaskTTL).Unix()
	rows, err := svc.dataAccessor.ListExportTasks(deadLine, 0)
	if err != nil {
		logging.LogWarnF("export service: restore tasks failed: %s", err.Error())
		return
	}

	exportDir, _ := pCommon.ResolvePath(exportDirName, pCommon.GetExecutableDir())
	recovered, interrupted := 0, 0
	for _, row := range rows {
		task := &ExportTask{
			TaskID: row.TaskID, ComCode: row.ComCode, Owner: row.Owner, TurnID: row.TurnID,
			Kind: row.Kind, From: row.From, To: row.To, MaxRows: row.MaxRows,
			Status: ExportTaskStatus(row.Status), Stage: StageType(row.Stage), Progress: row.Progress,
			TotalRows: row.TotalRows, Written: row.Written, Bytes: row.Bytes, Truncated: row.Truncated,
			FileName: row.FileName, Error: row.Error,
			CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, FinishedAt: row.FinishedAt,
		}
		task.file = pCommon.ResolveRealPath(filepath.Join(exportDir, task.FileName))

		switch task.Status {
		case ExportTaskStatusQueued, ExportTaskStatusRunning, ExportTaskStatusCanceling:
			// 进程重启导致的中断:统一收敛为 interrupted(任务终态,可重跑)
			task.Status = ExportTaskStatusInterrupted
			task.Stage = StageFinalizing
			task.Error = "interrupted: service restarted"
			task.FinishedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
			task.UpdatedAt = task.FinishedAt
			_ = os.Remove(task.file) // 半成品不留
			svc.persist(task)
			interrupted++
		default:
			// 已完成/失败:文件还在就恢复可见,文件没了就标记为expired
			if _, statErr := os.Stat(task.file); statErr != nil && task.Status == ExportTaskStatusDone {
				task.Status = ExportTaskStatusExpired
				svc.persist(task)
				continue
			}
			recovered++
		}

		svc.lock.Lock()
		svc.tasks[task.TaskID] = task
		svc.lock.Unlock()
	}

	logging.LogInfoF("export service: restore done,recovered:%d,interrupted:%d", recovered, interrupted)
}

// ListTasks 便于UI实现导出历史的页面
func (svc *ExportService) ListTasks(owner string) []*ExportTask {
	svc.lock.RLock()
	defer svc.lock.RUnlock()

	out := make([]*ExportTask, 0, len(svc.tasks))
	for _, task := range svc.tasks {
		if task.Owner == owner {
			copied := *task
			copied.cancel = nil
			copied.file = pCommon.BlankString
			out = append(out, &copied)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

func (svc *ExportService) StartExportCleaner() {
	err := concurrency.GetTaskManager().Daemon(concurrency.RoutineSpec{
		Name:  "diagnostic-export-cleaner",
		Panic: concurrency.RecoverPanic,
		Fn: func(ctx context.Context) error {
			tick := time.NewTicker(exportCleanInterval)
			defer tick.Stop()

			svc.cleanup()
			for {
				select {
				case <-ctx.Done():
					logging.LogInfoF("export service: export cleaner exit")
					return nil
				case <-tick.C:
					svc.cleanup()
				}
			}
		},
	})
	if err != nil {
		logging.LogWarnF("export service: start export cleaner failed: %s", err.Error())
	}
}

func (svc *ExportService) Cancel(comCode, owner, taskId string) (*ExportTask, error) {
	svc.lock.Lock()
	task, ok := svc.tasks[taskId]
	if ok && task.Owner != owner {
		ok = false
	}
	if ok && task.Status == ExportTaskStatusRunning {
		task.Status = ExportTaskStatusCanceling
		task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
		if task.cancel != nil {
			task.cancel()
		}
	}
	svc.lock.Unlock()

	if !ok {
		return nil, exception2.UnMatchErrorEx2("export service: task not found: %s", taskId)
	}

	return svc.snapshot(task), nil
}

// VerifyFile 下载前校验文件:必须成功、属于该用户、文件存在
func (svc *ExportService) VerifyFile(comCode, owner, taskId string) (string, string, error) {
	task, err := svc.Status(comCode, owner, taskId)
	if err != nil {
		return pCommon.BlankString, pCommon.BlankString, err
	}

	if task.Status != ExportTaskStatusDone {
		return pCommon.BlankString, pCommon.BlankString, exception.RuntimeKind.Newf("export service: task %s is not ready(status=%s)", taskId, task.Status)
	}

	svc.lock.RLock()
	file := task.file
	svc.lock.RUnlock()

	if _, statErr := os.Stat(file); statErr != nil {
		return pCommon.BlankString, pCommon.BlankString, exception.RuntimeKind.Newf("export service: file missing:%s", statErr.Error())
	}

	return file, task.FileName, nil
}

// =========================== private functions & methods ============================

func (svc *ExportService) abort(ctx context.Context, task *ExportTask, file *os.File, err error) {
	_ = file.Close()
	_ = os.Remove(task.file) // 半成品不留

	if ctx.Err() != nil {
		svc.finish(task, ExportTaskStatusCancelled, pCommon.BlankString)
		return
	}

	svc.finish(task, ExportTaskStatusFailed, err.Error())
}

func (svc *ExportService) cleanup() {
	deadLine := pCommon.GetDatetimeUtilityInstance().GetNow().Add(-exportTaskTTL).Unix()

	svc.lock.Lock()
	removed := make([]*ExportTask, 0, 8)
	for id, task := range svc.tasks {
		if task.Status == ExportTaskStatusQueued || task.Status == ExportTaskStatusRunning ||
			task.Status == ExportTaskStatusCanceling {
			continue
		}

		if task.FinishedAt > 0 && task.FinishedAt > deadLine {
			continue
		}

		removed = append(removed, task)
		delete(svc.tasks, id)
	}
	svc.lock.Unlock()

	for _, task := range removed {
		_ = os.Remove(task.file)
		metrics.GetMetricsRepo().Counter("export_task_expired_total", metrics.Labels{"kind": task.Kind}).Inc()
	}

	if svc.dataAccessor != nil {
		if n, err := svc.dataAccessor.DeleteExportTasks(deadLine); err != nil {
			logging.LogWarnF("export service: delete export tasks failed: %s", err.Error())
		} else if n > 0 {
			logging.LogInfoF("export service: purge expired tasks,rows=%d", n)
		}
	}

	// 兜底:清理目录里没有对应任务的孤儿文件
	exportDir, _ := pCommon.ResolvePath(exportDirName, pCommon.GetExecutableDir())
	entries, err := os.ReadDir(exportDir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".csv") {
			continue
		}

		info, infoErr := entry.Info()
		if infoErr != nil || info.ModTime().Unix() > deadLine {
			continue
		}

		_ = os.Remove(filepath.Join(exportDir, entry.Name()))
	}
}

// 调用方必须先持有锁
func (svc *ExportService) checkQuotaLocked(owner string) error {
	global, mine := 0, 0
	for _, task := range svc.tasks {
		if task.Status != ExportTaskStatusQueued && task.Status != ExportTaskStatusRunning {
			continue
		}

		global++
		if task.Owner == owner {
			mine++
		}
	}

	if mine >= exportMaxActiveUser {
		return exception.RuntimeKind.Newf("export service: user already has %d running task(s)", mine)
	}

	if global >= exportMaxActiveGlobal {
		return exception.RuntimeKind.Newf("export service: too many running tasks(%d)", global)
	}

	return nil
}

// 执行任务的worker
func (svc *ExportService) run(ctx context.Context, task *ExportTask) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	//svc.lock.Lock()
	//task.Status = ExportTaskStatusRunning // 运行状态
	//task.Stage = StageCounting
	//task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	//svc.lock.Unlock()
	svc.markRunning(task)

	startAt := pCommon.GetDatetimeUtilityInstance().GetNow()

	file, err := pCommon.CreateFile(task.file)
	if err != nil {
		svc.finish(task, ExportTaskStatusFailed, "create file failed:"+err.Error())
		return nil
	}
	defer pCommon.Close(file)

	buffer := bufio.NewWriterSize(file, 64*1024)
	writer := csv.NewWriter(buffer)
	_ = writer.Write([]string{"\xEF\xBB\xBF"}) // BOM:确保excel打开不乱码

	// 估算总行数,作为进度分母
	var total int64
	if task.Kind == "probe" || task.Kind == "all" {
		if n, countErr := svc.dataAccessor.CountProbes(task.ComCode, task.TurnID, task.From, task.To); countErr == nil {
			total += n
		}
	}

	svc.lock.Lock()
	task.TotalRows = total
	svc.lock.Unlock()

	if task.Kind == "probe" || task.Kind == "all" {
		if err := svc.writeProbes(ctx, task, writer); err != nil {
			svc.abort(ctx, task, file, err)
			return nil
		}
	}

	if task.Kind == "probe" || task.Kind == "all" {
		if err := svc.writeApprovals(ctx, task, writer); err != nil {
			svc.abort(ctx, task, file, err)
			return nil
		}
	}

	writer.Flush()
	_ = buffer.Flush()
	_ = file.Sync()

	svc.lock.Lock()
	task.Stage = StageFinalizing
	svc.lock.Unlock()

	info, _ := file.Stat()
	if info != nil {
		svc.lock.Lock()
		task.Bytes = info.Size()
		svc.lock.Unlock()
	}

	svc.finish(task, ExportTaskStatusDone, "")
	metrics.GetMetricsRepo().Histogram("export_duration_ms", metrics.Labels{"kind": task.Kind}).
		Observe(float64(time.Since(startAt).Milliseconds()))

	return nil
}

func (svc *ExportService) writeProbes(ctx context.Context, task *ExportTask, writer *csv.Writer) error {
	svc.lock.Lock()
	task.Stage = StageProbing
	task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	svc.lock.Unlock()

	_ = writer.Write([]string{"table", "id", "neg_id", "session_id", "turn_id", "attempt", "round",
		"max_rounds", "seq", "tool", "args_digest", "args_bytes", "outcome", "elapsed_ms",
		"out_bytes", "out_digest", "out_head", "rule", "created_at"})

	var afterId int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		rows, err := svc.dataAccessor.ListProbes(task.ComCode, task.TurnID, task.From, task.To, afterId, defaultPageSize)
		if err != nil {
			return err
		}

		if len(rows) == 0 {
			return nil
		}

		for _, row := range rows {
			if task.MaxRows > 0 && task.Written >= task.MaxRows {
				svc.lock.Lock()
				task.Truncated = true
				svc.lock.Unlock()
				return nil
			}

			_ = writer.Write([]string{
				"t_negotiaton_probe",
				pCommon.Value2String(row.Id), row.NegID, row.SessionId, row.TurnId,
				pCommon.Value2String(row.Attempt), pCommon.Value2String(row.Round),
				pCommon.Value2String(row.MaxRounds), pCommon.Value2String(row.Seq),
				row.Tool, row.ArgsDigest, pCommon.Value2String(row.ArgsBytes), row.Outcome,
				pCommon.Value2String(row.ElapsedMs), pCommon.Value2String(row.OutBytes),
				row.OutDigest, row.OutHead, row.Rule, pCommon.Value2String(row.CreatedAt),
			})
			afterId = row.Id
			svc.bump(task, 1)
		}

		writer.Flush() // 每批落盘,UI 能看到进入与文件增长
		if len(rows) < defaultPageSize {
			return nil
		}
	}
}

func (svc *ExportService) writeApprovals(ctx context.Context, task *ExportTask, writer *csv.Writer) error {
	svc.lock.Lock()
	task.Stage = StageApproving
	svc.lock.Unlock()

	_ = writer.Write([]string{"table", "id", "neg_id", "session_id", "turn_id", "sender", "kind",
		"attempt", "stage", "tool", "rule", "decision", "requested_at", "decided_at", "waited_ms",
		"warning_count", "repeat_count", "sensitive", "path_digest", "path_masked", "reason", "created_at"})

	var afterId int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		rows, err := svc.dataAccessor.ListApprovals(task.ComCode, task.TurnID, task.From, task.To, afterId, defaultPageSize)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}

		for _, row := range rows {
			if task.MaxRows > 0 && task.Written >= task.MaxRows {
				svc.lock.Lock()
				task.Truncated = true
				svc.lock.Unlock()
				return nil
			}
			_ = writer.Write([]string{
				"t_approval",
				pCommon.Value2String(row.Id), row.NegID, row.SessionId, row.TurnId, row.Sender,
				row.Kind, pCommon.Value2String(row.Attempt), row.Stage, row.Tool, row.Rule,
				row.Decision, pCommon.Value2String(row.RequestedAt), pCommon.Value2String(row.DecidedAt),
				pCommon.Value2String(row.WaitedMs), pCommon.Value2String(row.WarningCount),
				pCommon.Value2String(row.RepeatCount), pCommon.Value2String(row.Sensitive),
				row.PathDigest, row.PathMasked, row.Reason, pCommon.Value2String(row.CreatedAt),
			})
			afterId = row.Id
			svc.bump(task, 1)
		}
		writer.Flush()
		if len(rows) < defaultPageSize {
			return nil
		}
	}
}

func (svc *ExportService) markRunning(task *ExportTask) {
	svc.lock.Lock()
	task.Status = ExportTaskStatusRunning
	task.Stage = StageCounting
	task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	snapshot := *task
	svc.lock.Unlock()

	snapshot.cancel = nil
	svc.persist(&snapshot)
}

// 进度抽样落库,每 10% 或 500 条记录落库
func (svc *ExportService) bump(task *ExportTask, delta int64) {
	svc.lock.Lock()

	task.Written += delta
	task.Stage = StageWriting
	persistNow := false

	if task.TotalRows > 0 {
		progress := int(task.Written * exportProgressScale / task.TotalRows)
		if progress > exportProgressScale-1 {
			progress = exportProgressScale - 1 // 完成前最多 99,避免 100%,但还没收尾
		}

		if progress/10 != task.Progress/10 { // 跨 10% 档位
			persistNow = true
		}
		task.Progress = progress
	}

	if task.Written%500 == 0 {
		persistNow = true
	}

	task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	snapshot := *task
	svc.lock.Unlock()

	metrics.GetMetricsRepo().Counter("export_rows_total", metrics.Labels{"kind": task.Kind}).Inc()

	if persistNow {
		snapshot.cancel = nil
		svc.persist(&snapshot) // 抽样落库
	}
}

func (svc *ExportService) finish(task *ExportTask, status ExportTaskStatus, errText string) {
	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()

	svc.lock.Lock()
	task.Status = status
	task.Error = errText
	task.FinishedAt = now
	task.UpdatedAt = now
	if status == ExportTaskStatusDone {
		task.Progress = exportProgressScale
	}
	if status == ExportTaskStatusFailed || status == ExportTaskStatusCancelled {
		task.cancel = nil
	}
	svc.lock.Unlock()

	svc.persist(task) // 终态落库

	metrics.GetMetricsRepo().Counter("export_task_total", metrics.Labels{"status": string(status)}).Inc()

	if status == ExportTaskStatusDone {
		// 文件字节数只有终态才有意义,在这里可以一次任务一次计量
		metrics.GetMetricsRepo().
			Counter("export_bytes_total", metrics.Labels{"kind": task.Kind}).
			Add(task.Bytes)
	}

	if status == ExportTaskStatusFailed {
		logging.LogErrorF("export service: task=%s failed, error=%s", task.TaskID, errText)
	}
}

func (svc *ExportService) snapshot(task *ExportTask) *ExportTask {
	svc.lock.RLock()
	defer svc.lock.RUnlock()

	return svc.snapshotLocked(task)
}

// 调用方必须已经持有锁
func (svc *ExportService) snapshotLocked(task *ExportTask) *ExportTask {
	copied := *task
	copied.cancel = nil
	copied.file = pCommon.BlankString
	return &copied
}

// 调用者要先持有锁
func (svc *ExportService) getReusableLocked(candidate *ExportTask) *ExportTask {
	if candidate == nil {
		return nil
	}
	now := pCommon.GetDatetimeUtilityInstance().GetNow()
	for _, task := range svc.tasks {
		if task.ComCode != candidate.ComCode || task.Owner != candidate.Owner || task.TurnID != candidate.TurnID ||
			task.Kind != candidate.Kind {
			continue
		}
		if task.MaxRows < candidate.MaxRows {
			continue
		}
		if task.From > candidate.From {
			continue
		}
		if candidate.To-task.To > int64(exportReuseWindowsTolerance/time.Second) {
			continue
		}

		switch task.Status {
		case ExportTaskStatusQueued, ExportTaskStatusRunning:
			return task // 正在运行直接复用
		case ExportTaskStatusDone:
			// 文件还在 + 剩余有效期足够,复用
			if task.file == pCommon.BlankString {
				continue
			}

			if _, err := os.Stat(task.file); err != nil {
				continue
			}

			if time.Unix(task.CreatedAt, 0).Add(exportTaskTTL).Sub(now) < exportReuseMinRemaining {
				continue // 快过期了,重跑一份更稳
			}

			return task
		default:
			continue // 失败/取消/中断/过期:允许重新导出
		}
	}

	return nil
}

// 将导出任务快照写入到数据库中
func (svc *ExportService) persist(task *ExportTask) {
	if svc.dataAccessor == nil {
		return
	}

	row := &dataobject.TExportTask{
		TaskID: task.TaskID, ComCode: task.ComCode, Owner: task.Owner,
		TurnID: task.TurnID, Kind: task.Kind, From: task.From, To: task.To, MaxRows: task.MaxRows,
		Status: string(task.Status), Stage: string(task.Stage), Progress: task.Progress,
		TotalRows: task.TotalRows, Written: task.Written, Bytes: task.Bytes,
		Truncated: task.Truncated, FileName: task.FileName, Error: task.Error,
		CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt, FinishedAt: task.FinishedAt,
	}

	if err := svc.dataAccessor.SaveExportTask(row); err != nil {
		logging.LogWarnF("export service: persist task failed,task=%s,error=%s\", task.TaskID, err.Error()")
	}
}
