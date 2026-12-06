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
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"my.favorite/cclawservice/exception"
	"my.favorite/cclawservice/harness/observatory/metrics"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	exception2 "my.favorite/platformutility/exception"
	"my.favorite/platformutility/logging"
)

const (
	exportDirName         = "export"       // 导出文件所在的目录
	exportTaskTTL         = 24 * time.Hour // 任务与文件的保留期
	exportCleanInterval   = 1 * time.Hour
	exportMaxActiveUser   = 1 // 每用户同时最多任务个数
	exportMaxActiveGlobal = 4 // 全局最多提供的任务数

	exportProgressScale = 100

	defaultPageSize = 100 // 每页默认的记录条数
)

type ExportTaskStatus string

const (
	ExportTaskStatusQueued    ExportTaskStatus = "queued"
	ExportTaskStatusRunning   ExportTaskStatus = "running"
	ExportTaskStatusDone      ExportTaskStatus = "done"
	ExportTaskStatusFailed    ExportTaskStatus = "failed"
	ExportTaskStatusCanceling ExportTaskStatus = "cancelling"
	ExportTaskStatusCancelled ExportTaskStatus = "cancelled"
	ExportTaskStatusExpired   ExportTaskStatus = "expired"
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
	Owner   string
	TurnId  string
	Kind    string
	From    int64
	To      int64
	MaxRows int64
}

// ExportTask 一个任务的对外输出视图
type ExportTask struct {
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
	lock  sync.RWMutex
	tasks map[string]*ExportTask

	observatoryService *ObservabilityService
}

var exportService = pCommon.GetSingleton(func() *ExportService {
	return &ExportService{
		tasks:              make(map[string]*ExportTask),
		observatoryService: nil,
	}
}).Instance()

func GetExportService(svc *ObservabilityService) *ExportService {
	if exportService.observatoryService != nil {
		t := reflect.TypeOf(exportService.observatoryService)
		if t == reflect.TypeOf(ObservabilityService{}) {
			return exportService
		}
	}

	exportService.observatoryService = svc
	return exportService
}

// Start 新建任务并异步执行
func (svc *ExportService) Start(input ExportStartInput) (*ExportTask, error) {
	if svc.observatoryService == nil {
		return nil, exception.RuntimeKind.Newf("export service: observability service not initialized")
	}

	if strings.TrimSpace(input.TurnId) == pCommon.BlankString {
		return nil, exception2.ParameterEmptyErrorEx("export service: turnId is required")
	}

	now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	task := &ExportTask{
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

	if err := svc.checkQuota(task.Owner); err != nil {
		return nil, err
	}

	exportDir, _ := pCommon.ResolvePath(exportDirName, pCommon.GetExecutableDir())
	if err := pCommon.CreateDir(exportDir); err != nil {
		return nil, exception.RuntimeKind.New(err.Error())
	}

	task.FileName = fmt.Sprintf("diagnostic_%s_%s_%d.csv", task.TurnID, task.Kind, task.CreatedAt)
	task.file = pCommon.ResolveRealPath(filepath.Join(exportDir, task.FileName))

	svc.lock.Lock()
	svc.tasks[task.TurnID] = task
	svc.lock.Unlock()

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

func (svc *ExportService) Status(owner, taskId string) (*ExportTask, error) {
	svc.lock.RLock()
	task, ok := svc.tasks[taskId]
	svc.lock.RUnlock()

	if !ok {
		return nil, exception2.UnMatchErrorEx2("export service: task not found: %s", taskId)
	}

	if task.Owner != owner {
		return nil, exception2.UnMatchErrorEx2("export service: task owner is %s, but %s", task.Owner, owner)
	}

	return svc.snapshot(task), nil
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

func (svc *ExportService) Cancel(owner, taskId string) (*ExportTask, error) {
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
func (svc *ExportService) VerifyFile(owner, taskId string) (string, string, error) {
	task, err := svc.Status(owner, taskId)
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

func (svc *ExportService) checkQuota(owner string) error {
	svc.lock.RLock()
	defer svc.lock.RUnlock()

	global, mine := 0, 0
	for _, task := range svc.tasks {
		if task.Status != ExportTaskStatusQueued && task.Status != ExportTaskStatusRunning {
			continue
		}

		global++
		if owner != pCommon.BlankString && task.Owner == owner {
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

	svc.lock.Lock()
	task.Status = ExportTaskStatusRunning // 运行状态
	task.Stage = StageCounting
	task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	svc.lock.Unlock()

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
		if n, countErr := svc.observatoryService.CountProbes(task.TurnID, task.From, task.To); countErr == nil {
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

		rows, err := svc.observatoryService.Probes(task.TurnID, task.From, task.To, afterId, defaultPageSize)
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

		rows, err := svc.observatoryService.Approvals(task.TurnID, task.From, task.To, afterId, defaultPageSize)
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

func (svc *ExportService) bump(task *ExportTask, delta int64) {
	svc.lock.Lock()
	defer svc.lock.Unlock()

	task.Written += delta
	task.Stage = StageWriting
	if task.TotalRows > 0 {
		progress := int(task.Written * exportProgressScale / task.TotalRows)
		if progress > exportProgressScale-1 {
			progress = exportProgressScale - 1 // 完成前最多 99,避免 100%,但还没收尾
		}
		task.Progress = progress
	}

	task.UpdatedAt = pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
	metrics.GetMetricsRepo().Counter("export_rows_total", metrics.Labels{"kind": task.Kind}).Inc()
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

	metrics.GetMetricsRepo().Counter("export_task_total", metrics.Labels{"status": string(status)}).Inc()

	if status == ExportTaskStatusFailed {
		logging.LogErrorF("export service: task=%s failed, error=%s", task.TaskID, errText)
	}
}

func (svc *ExportService) snapshot(task *ExportTask) *ExportTask {
	svc.lock.RLock()
	defer svc.lock.RUnlock()

	copied := *task
	copied.cancel = nil
	copied.file = pCommon.BlankString
	return &copied
}
