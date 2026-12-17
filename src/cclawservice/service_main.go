/*
* webservice的入口类
 */

package cclawservice

import (
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	selfconfig "my.favorite/cclawservice/config"
	selfController "my.favorite/cclawservice/controller"
	exception2 "my.favorite/cclawservice/exception"
	hCommon "my.favorite/cclawservice/harness/common"
	"my.favorite/cclawservice/harness/ctxmgr"
	"my.favorite/cclawservice/harness/observatory"
	selfInterceptor "my.favorite/cclawservice/interceptor"
	"my.favorite/cclawservice/model/dataaccessor"
	"my.favorite/cclawservice/model/repo"
	"my.favorite/cclawservice/runtime"
	"my.favorite/cclawservice/service"
	core2 "my.favorite/cclawservice/service/core"
	pCommon "my.favorite/platformutility/common"
	"my.favorite/platformutility/concurrency"
	"my.favorite/platformutility/config"
	"my.favorite/platformutility/database"
	"my.favorite/platformutility/database/core"
	"my.favorite/platformutility/exception"
	"my.favorite/platformutility/logging"
	"my.favorite/platformutility/memory_db"
	"my.favorite/platformutility/memory_db/common"
	"my.favorite/platformutility/webbase"
	"my.favorite/platformutility/webbase/middleware/basic"
	"my.favorite/platformutility/webbase/middleware/filter"
	"my.favorite/platformutility/webbase/middleware/interceptor"

	cCommon "my.favorite/cclawservice/common"
)

type ServiceMain struct {
	version string

	//系统配置
	configFileName string
	configHelper   *config.ConfigurationHelper
	serviceConfig  selfconfig.ServiceConfig // 服务本身的配置
	chatConfig     selfconfig.ChatConfig
	privacyConfig  selfconfig.PrivacyConfig // 服务本身的隐私配置信息
	storageConfig  config.DataStorageConfig // 服务所需的存储配置信息

	//web服务
	baseRouter     *webbase.BaseRouter
	observatorySvc *service.ObservabilityService
	exportSvc      *service.ExportService

	//数据读写相关，RDB,Redis等
	database core.IBaseDatabase
	memoryDB common.IMemoryDB

	// agents related
	defaultAgentConfigHelper *config.ConfigurationHelper
	agentRepo                *repo.AgentRepository
	agentFileRepo            *ctxmgr.AgentFileRepository
	agentDocCache            *ctxmgr.AgentDocumentCache

	// 并发闸:流式(SSE)在飞连接数、全局聊天在飞请求数(各自上限在 Init 按 ini 配置)
	concurrent concurrency.IConcurrencyController
}

// NewMainApp 相当于构造函数
func NewMainApp(versionString string, confFileName string) *ServiceMain {
	return &ServiceMain{
		version: versionString,

		configFileName: strings.TrimSpace(confFileName),
		configHelper:   nil,
		baseRouter:     nil,
		database:       nil,
		memoryDB:       nil,

		defaultAgentConfigHelper: nil,
	}
}

func (m *ServiceMain) Init() error {
	if len(m.configFileName) == 0 {
		logging.LogErrorF("[Init] config file name is required,confuse to startup.")
		return exception.ParameterEmptyErrorEx("config file name is required,confuse to startup.")
	}

	// 1. format the configuration filename
	m.configFileName = filepath.ToSlash(m.configFileName)

	// 2. load configuration
	var err error
	m.configHelper, err = config.GetConfigurationHelper(m.configFileName)
	if err != nil {
		logging.LogErrorF("[Init] config file %s error: %s,confuse to startup", m.configFileName, err.Error())
		return exception.ConfigErrorEx2("[Init] config file %s error: %s,confuse to startup", m.configFileName, err.Error())
	}

	err = m.configHelper.LoadConfiguration()
	if err != nil {
		logging.LogErrorF("[Init] failed to load %s error: %s,confuse to startup", m.configFileName, err.Error())
		return exception.ConfigErrorEx2("[Init] failed to load %s error: %s,confuse to startup", m.configFileName, err.Error())
	}

	// 并发闸上限(ini [server],<=0 用默认):全局并发限制 + 流式并发限制
	m.serviceConfig, _ = selfconfig.LoadServiceConfig(m.configHelper)
	m.privacyConfig, _ = selfconfig.LoadPrivacyConfig(m.configHelper)
	m.storageConfig, _ = config.LoadDataStorageConfig(m.configHelper)
	m.concurrent = concurrency.GetConcurrentController(m.serviceConfig.Server.MaxChatConcurrency)

	// 3. initialize the app
	m.memoryDB = memory_db.CreateMemoryDb(m.storageConfig)
	if m.memoryDB == nil {
		logging.LogErrorF("[Init] memory db init failed")
		return exception.MemoryDbErrEx("memory db init failed")
	}

	m.database = database.GetGormDatabase(m.storageConfig)
	err = m.database.Open()
	if err != nil {
		logging.LogErrorF("[Init] failed to open database %s", err.Error())
		return exception.DatabaseErrorEx2("failed to open database,error:%s", err.Error())
	}

	// 4. load the agent configurations
	_ = m.loadAgentConfigurations() //加载失败不影响启动系统

	// 5. initializes the webserver
	m.baseRouter = webbase.GetBaseRouter() //baseRouter必须全局唯一，否则端口会被占用
	if m.baseRouter == nil {
		logging.LogErrorF("[Init] web router init failed")
		return exception.WebServerErrEx("web router init failed")
	}

	// 6. 创建可观测性服务
	m.observatorySvc, err = service.GetObservatoryService(m.database)
	if err != nil {
		logging.LogErrorF("failed to create observatory service,err:%s", err.Error())
		return exception2.RuntimeKind.Newf("failed to get observatory service,error:%s", err.Error())
	}
	m.exportSvc, err = service.GetExportService(m.database)
	if err != nil {
		logging.LogErrorF("failed to create observatory service,err:%s", err.Error())
		return exception2.RuntimeKind.Newf("failed to get observatory service,error:%s", err.Error())
	}

	m.setGlobalFilter()

	v := m.setupApiFilters()
	if !v {
		return exception.WebServerErrEx("api filters init failed")
	}

	m.setupSwaggerController()

	observatory.RegisterObservatory(m.database, m.privacyConfig)
	//收敛崩溃/重启遗留的pending审批行
	if obsAccessor, accErr := dataaccessor.GetObservabilityAccessor(m.database); accErr == nil && obsAccessor != nil {
		now := pCommon.GetDatetimeUtilityInstance().GetNow().Unix()
		cutoff := now - int64(m.chatConfig.Negotiation.ApprovalPendingAbandonTimeout)*60
		if n, abandonErr := obsAccessor.FailStagePending(cutoff, string(observatory.ApprovalDecisionInterrupted)); abandonErr != nil {
			logging.LogWarnF("[Init] converge stale pending approvals failed: %s", abandonErr.Error())
		} else if n > 0 {
			observatory.OnCounter("obs_pending_abandon_total", map[string]any{"table": "t_approval"})
			logging.LogInfoF("[Init] converged %d stale pending approvals (older than %d min)", n, m.chatConfig.Negotiation.ApprovalPendingAbandonTimeout)
		}
	}

	// 启动清理残留所需的daemon
	observatory.StartRetentionCleaner() // 启动diagnostic 清理daemon
	m.exportSvc.StartExportCleaner()    // 导出任务/文件,24h TTL清理

	return nil
}

func (m *ServiceMain) SetupHealthController() error {
	healthController := selfController.GetProjectHealthController(m.version, map[string]func() error{
		"db_detector":    m.database.Ping,
		"redis_detector": m.memoryDB.PingMemoryDb,
	})

	err := m.baseRouter.SetupController(webbase.HttpMethodGet, cCommon.RelativeHealthUrl, healthController.Health)
	if err != nil {
		logging.LogErrorF("[SetupHealthController] failed to setup health controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup health controller,error:%s", err.Error())
	}

	// 兼容 /api/k8s等
	if err = m.baseRouter.SetupController(webbase.HttpMethodGet, cCommon.BasePath+cCommon.RelativeHealthUrl, healthController.Health); err != nil {
		logging.LogWarnF("[SetupHealthController] register %s alias failed:%s", cCommon.BasePath+cCommon.RelativeHealthUrl, err.Error())
	}

	return nil
}

func (m *ServiceMain) SetupLoginController() error {
	loginService, err := service.GetLoginService(m.memoryDB, m.database) //创建实现登录的业务逻辑对象
	if err != nil {
		logging.LogErrorF("failed to create login service,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to create login service,error:%s", err.Error())
	}
	loginController := selfController.GetLoginController(loginService)

	urlFunMap := make(map[string]gin.HandlerFunc)
	urlFunMap[cCommon.RelativeLoginUrl] = loginController.Login
	urlFunMap[cCommon.RelativeLogoutUrl] = loginController.Logout

	authInter := selfInterceptor.GetAuthenticationInterceptor(loginService)
	tempStr, _ := m.configHelper.GetStringValueDefault("security", "unWantedToken", "")
	urls := strings.Split(tempStr, ",")
	authInter.SetupUnwantedTokenUrls(urls)

	interceptors := interceptor.GetInterceptors()
	err = interceptors.RegistryInterceptor(authInter)
	if err != nil {
		logging.LogErrorF("failed to setup logging controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup logging controller,error:%s", err.Error())
	}

	err = m.baseRouter.SetupControllerEx(webbase.HttpMethodGet|webbase.HttpMethodPost, basic.APIGroupRequire, urlFunMap, interceptors)
	if err != nil {
		logging.LogErrorF("failed to setup logging controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup logging controller,error:%s", err.Error())
	}

	return nil
}

func (m *ServiceMain) SetupAgentController() error {
	agentService, err := service.GetAgentService(m.database)
	if err != nil {
		logging.LogErrorF("failed to create agent service,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to create agent service,error:%s", err.Error())
	}
	agentController := selfController.GetAgentController(agentService)

	urlFunMap := make(map[string]gin.HandlerFunc)
	urlFunMap[cCommon.RelativeGetLLMProviders] = agentController.GetLLMProviders
	urlFunMap[cCommon.RelativeAddLLMProvider] = agentController.AddLLMProvider
	urlFunMap[cCommon.RelativeUpdateLLMProvider] = agentController.UpdateLLMProvider
	urlFunMap[cCommon.RelativeRemoveLLMProvider] = agentController.RemoveLLMProvider

	urlFunMap[cCommon.RelativeGetAgents] = agentController.GetAgents
	urlFunMap[cCommon.RelativeAddAgent] = agentController.AddAgent
	urlFunMap[cCommon.RelativeUpdateAgent] = agentController.UpdateAgent
	urlFunMap[cCommon.RelativeRemoveAgent] = agentController.RemoveAgent

	urlFunMap[cCommon.RelativeGetAgentStartupFiles] = agentController.GetStartupFiles
	urlFunMap[cCommon.RelativeGetAgentStartupFile] = agentController.GetStartupFile

	urlFunMap[cCommon.RelativeGetSkills] = agentController.GetSkills
	urlFunMap[cCommon.RelativeAddSkill] = agentController.AddSkill
	urlFunMap[cCommon.RelativeUpdateSkill] = agentController.UpdateSkill
	urlFunMap[cCommon.RelativeRemoveSkill] = agentController.RemoveSkill

	// 复用登录控制器创建的 APIGroupRequire 分组(其 DoFilter 已挂载认证 interceptor),
	// 因此本方法必须后于 SetupLoginController 调用,即可保证新 API 自动经过 token 校验。
	interceptors := interceptor.GetInterceptors()
	err = m.baseRouter.SetupControllerEx(webbase.HttpMethodGet|webbase.HttpMethodPost, basic.APIGroupRequire, urlFunMap, interceptors)
	if err != nil {
		logging.LogErrorF("failed to setup agent controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup agent controller,error:%s", err.Error())
	}

	return nil
}

func (m *ServiceMain) SetupChatController() error {
	// 获取聊天的配置信息
	m.chatConfig, _ = selfconfig.LoadChatConfig(m.configHelper)

	// 获取拦截器、filter
	interceptors := interceptor.GetInterceptors()

	// 工具执行的配置规则
	toolRules := core2.GetToolConfigRules(m.chatConfig)
	chatService := service.GetChattingService(m.database, m.chatConfig, m.agentRepo, toolRules)
	chatController := selfController.GetChatController(m.chatConfig, chatService, m.concurrent)

	urlFunMap := make(map[string]gin.HandlerFunc)
	urlFunMap[cCommon.RelativeChatUrl] = chatController.Chat
	urlFunMap[cCommon.RelativeChatStreamUrl] = chatController.ChatStream
	urlFunMap[cCommon.RelativeChatApprovalUrl] = chatController.ApproveChat
	urlFunMap[cCommon.RelativeChatInterruptUrl] = chatController.InterruptChat
	urlFunMap[cCommon.RelativeReportUrl] = chatController.ViewFile
	urlFunMap[cCommon.RelativeGetSessionsUrl] = chatController.GetSessions
	urlFunMap[cCommon.RelativeGetSessionTurnsUrl] = chatController.GetSessionTurns
	urlFunMap[cCommon.RelativePlanResult] = chatController.GetPlans

	// 复用登录控制器创建的 APIGroupRequire 分组(含认证 interceptor),
	// 因此本方法必须后于 SetupLoginController 调用。
	err := m.baseRouter.SetupControllerEx(webbase.HttpMethodPost, basic.APIGroupRequire, urlFunMap, interceptors)
	if err != nil {
		logging.LogErrorF("failed to setup chat controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup chat controller,error:%s", err.Error())
	}

	// 注册metrics,diagnostic
	observatoryController := selfController.GetObservabilityController(m.exportSvc, m.observatorySvc)
	observatoryUrlFuncMap := map[string]gin.HandlerFunc{
		cCommon.RelativeDiagnosticUrl:             observatoryController.Diagnostic,
		cCommon.RelativeDiagnosticTaskExportUrl:   observatoryController.DiagnosticExportStart,
		cCommon.RelativeDiagnosticTaskStatusUrl:   observatoryController.DiagnosticExportStatus,
		cCommon.RelativeDiagnosticTaskDownloadUrl: observatoryController.DiagnosticExportDownload,
		cCommon.RelativeDiagnosticTaskCancelUrl:   observatoryController.DiagnosticExportCancel,
		cCommon.RelativeMetricsUrl:                observatoryController.Metric,
	}
	err = m.baseRouter.SetupControllerEx(webbase.HttpMethodGet|webbase.HttpMethodPost, basic.APIGroupRequire, observatoryUrlFuncMap, interceptors)
	if err != nil {
		logging.LogErrorF("failed to setup observatory controller,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup observatory controller,error:%s", err.Error())
	}
	return nil
}

func (m *ServiceMain) SetupServer() error {
	err := m.baseRouter.SetupServer(m.serviceConfig)
	if err != nil {
		logging.LogErrorF("[SetupServer] failed to setup server,err:%s", err.Error())
		return exception.WebServerErrEx2("failed to setup server,error:%s", err.Error())
	}

	return nil
}

func (m *ServiceMain) Startup() error {
	//sslEnabled, _ := m.configHelper.GetBoolValueDefault("server", "ssl", false)
	// 启动失败（如端口被占用）时返回错误，由入口退出并执行 Destroy 清理资源，避免进程「假活」
	if !m.baseRouter.Startup(m.serviceConfig.Server.SSLEnabled) {
		logging.LogErrorF("[Startup] web server failed to start")
		return exception.WebServerErrEx("web server start failed")
	}

	return nil
}

func (m *ServiceMain) Shutdown() {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
}

func (m *ServiceMain) Destroy() {
	if m.baseRouter != nil {
		_ = m.baseRouter.Shutdown()
	}
	_ = concurrency.GetTaskManager().Close(nil) // CancelScope + CancelDaemon + Drain等

	runtime.GetTransportPool().Close()           // 彻底关闭所有链接
	concurrency.GetConcurrentAdvance().Destroy() //释放agent gate
	runtime.GetToolsSearch().Destroy()           //释放工具仓库

	if m.agentRepo != nil {
		m.agentRepo.Destroy()
	}

	if m.agentDocCache != nil {
		m.agentDocCache.Destroy()
	}

	if m.agentFileRepo != nil {
		m.agentFileRepo.Destroy()
	}

	if m.database != nil {
		m.database.Close()
	}

	if m.memoryDB != nil {
		_ = m.memoryDB.CloseMemoryDb()
	}

	if m.defaultAgentConfigHelper != nil {
		m.defaultAgentConfigHelper.Destroy()
	}

	if m.configHelper != nil {
		m.configHelper.Destroy()
	}

	// 这个一定要放在最后,退出前的日志还在缓冲区中
	logging.CloseLogger() // 日志最后刷盘
}

// ================================== private function & methods ==========================

func (m *ServiceMain) loadAgentConfigurations() error {
	// 1.首先判断所需的目录是否存在
	workSpaceDir := filepath.Join(pCommon.GetExecutableDir(), hCommon.AgentServiceWorkspaceDirName)
	_ = pCommon.CreateDir(workSpaceDir)

	// 2. 加载agent的默认配置信息
	configDir := filepath.Join(pCommon.GetExecutableDir(), "config")
	defaultAgentConfigFile := filepath.Join(configDir, hCommon.DefaultAgentConfigFile)
	m.defaultAgentConfigHelper, _ = config.GetConfigurationHelper(defaultAgentConfigFile)
	_ = m.defaultAgentConfigHelper.LoadConfiguration()

	// 3. load the agent & LLM providers configuration from the database
	if m.agentRepo == nil {
		m.agentRepo = repo.GetAgentRepository(m.database)
	}

	// 3.1 agent 配置缓存 TTL(多实例下各实例从 DB 刷新配置;单位秒,<=0 禁用)
	agents := m.agentRepo.LoadAllAgents(int64(m.storageConfig.DBConfig.ReloadCacheTTL))

	// 4. warm up the prompt repository with the default workspace (best-effort)
	if m.agentFileRepo == nil {
		m.agentFileRepo = ctxmgr.GetAgentFileRepository()
	}
	for _, agent := range agents {
		agentWorkspaceRoot, _ := hCommon.BuildAgentBootstrapRoot(agent)
		m.agentFileRepo.GetStartupFiles(agentWorkspaceRoot)
	}

	if m.agentDocCache == nil {
		m.agentDocCache = ctxmgr.GetAgentDocCache()
	}

	// 5.warm up the system tools when startup
	systemTools := m.agentRepo.GetSystemTools()
	_ = m.agentDocCache.LoadSystemTools(systemTools)

	return nil
}

func (m *ServiceMain) setGlobalFilter() {
	corsFilter := filter.GetCorsFilter()
	corsFilter.SetupAllowedOrigins2(m.serviceConfig.Security.AllowedOrigins)

	recoveryFilter := filter.GetRecoveryFilter()

	err := m.baseRouter.SetupFilter(recoveryFilter, corsFilter) //注册全局filter
	if err != nil {
		logging.LogWarnF("[setGlobalFilterAndSwagger] failed to setup global filter,err:%s", err.Error())
	}
}

func (m *ServiceMain) setupApiFilters() bool {
	if len(m.serviceConfig.Security.SignKey) == 0 {
		logging.LogErrorF("[SetupGlobalFilterAndController] signKey is required,confuse to startup")
		return false
	}

	// 1 setup business filter
	loggingFilter := filter.GetLoggingFilter()        //NewLoggingFilter(basic.FilterOrderLogging)
	reqPreprocessFilter := filter.GetRecoveryFilter() //NewRequestPreprocessFilter(basic.FilterOrderReqPre)
	addressFilter := filter.GetAddressFilter()        //NewAddressFilter(basic.FilterOrderAddress)
	addressFilter.SetupAllowedUrls(m.serviceConfig.Security.AllowedUrl)

	trafficFilter := filter.GetTrafficFilter(m.memoryDB) //NewTrafficFilter(basic.FilterOrderTraffic, m.memoryDB)
	// 免除流量控制的 URL(如交互式聊天流接口,避免被 IP/IP+API 频率上限在长会话中误伤)
	trafficFilter.SetupUnTrafficUrl(m.serviceConfig.Security.UnTrafficUrl)

	securityFilter := filter.GetSecurityFilter(m.memoryDB, m.serviceConfig.Security.SignKey) //NewSecurityFilter(basic.FilterOrderSecurity, m.memoryDB, signKey)
	securityFilter.SetupDeSecurityFilter(m.serviceConfig.Security.DeSecurityUrl)

	err := m.baseRouter.SetupAPIGroupFilter(cCommon.BasePath, loggingFilter, reqPreprocessFilter, addressFilter, trafficFilter, securityFilter)
	if err != nil {
		logging.LogErrorF("[SetupFilters] failed to setup global filters,err: %s,confuse to start.", err.Error())
		return false
	}

	return true
}

func (m *ServiceMain) setupSwaggerController() {
	if !m.serviceConfig.Server.SwaggerEnabled {
		logging.LogInfoF("[SetupSwaggerController] Swagger is disabled by config")
		return
	}

	err := m.baseRouter.SetupController(webbase.HttpMethodGet, "/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	if err != nil {
		logging.LogWarnF("[setGlobalFilterAndSwagger], failed to setup swagger controller,err:%s", err.Error())
	}
}
