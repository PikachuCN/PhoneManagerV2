package com.mcms.phonemanager.agent.core

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import com.mcms.phonemanager.agent.AgentApp
import com.mcms.phonemanager.agent.R
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import com.mcms.phonemanager.agent.ime.AgentInputMethodService
import com.mcms.phonemanager.agent.ime.ClipboardBridge
import com.mcms.phonemanager.agent.ime.ImeController
import com.mcms.phonemanager.agent.projection.ProjectionProtocol
import com.mcms.phonemanager.agent.projection.RecordingUploader
import com.mcms.phonemanager.agent.projection.ScreenProjectionService
import com.mcms.phonemanager.agent.tunnel.CellularNetworkBinder
import com.mcms.phonemanager.agent.tunnel.NioProxyEngine
import com.mcms.phonemanager.agent.tunnel.SmuxSession
import com.mcms.phonemanager.agent.tunnel.SmuxStream
import com.mcms.phonemanager.agent.tunnel.TunnelClient
import com.mcms.phonemanager.agent.ui.MainActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONArray
import org.json.JSONObject
import java.time.LocalTime
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

/**
 * Layer 1 Keep-Alive & Central Orchestrator Service (`foregroundServiceType="dataSync|specialUse"`).
 *
 * Coordinates:
 * - One-time token enrollment -> per-device `deviceSecret`
 * - Persistent Smux v2 reverse tunnel ([TunnelClient])
 * - Single-thread NIO proxy engine ([NioProxyEngine]) + forced 4G/5G [CellularNetworkBinder]
 * - Adaptive [PowerPolicy] telemetry heartbeats + [RingLogBuffer] batch upload
 * - Remote command execution, OTA upgrade state machine, Enterprise Policy enforcement,
 *   and on-demand [AgentAccessibilityService] bridging.
 */
class CoreManageService : Service(), TunnelClient.TunnelListener {

    data class UiSnapshot(
        val enrolled: Boolean,
        val tunnelState: String,
        val statusDetail: String,
        val cellularReady: Boolean,
        val accessibilityEnabled: Boolean,
        val batteryWhitelisted: Boolean,
        val enterpriseMode: Boolean,
        val deviceName: String,
        val assetCode: String,
        val groupName: String,
        val deviceUuid: String,
        val serverUrl: String,
        val serverUrls: List<String> = emptyList(),
        val activeServerIsLan: Boolean = false,
        val hasBootstrapConfig: Boolean = false,
        val backupServerUrl: String,
        val canFallbackServer: Boolean,
        val activeConnections: Int,
        val enrolling: Boolean,
        val otaPhase: String,
        val otaProgress: Int,
        val otaMessage: String,
        val otaUpdateSeq: Long,
        val otaHasCachedApk: Boolean = false,
        val otaTargetVersionName: String = "",
        val otaNeedsInstallPermission: Boolean = false,
        val profile: AgentConfig.DeviceProfile = AgentConfig.DeviceProfile(),
        val quota: TrafficStatsTracker.QuotaStatus = TrafficStatsTracker.QuotaStatus(),
        val keepAliveMode: String = ScreenKeepAliveCoordinator.MODE_SMART,
        val tunnelTransport: String = TunnelClient.TRANSPORT_DEFAULT,
        val opsPasswordRequired: Boolean = false,
        val lockedPolicy: LockedScreenPolicy = LockedScreenPolicy(),
        val showPublicIp: Boolean = true,
        val showProxyPort: Boolean = true,
        val showHardwareIds: Boolean = true,
        val modelDisplay: String = "",
        val androidVersionDisplay: String = "",
        val osName: String = "",
        val osVersion: String = "",
        val osBuild: String = "",
        val imeEnabled: Boolean = false,
        val imeActive: Boolean = false,
        val imeAutoSwitch: Boolean = false,
        val batteryLevel: Int = -1,
        val isCharging: Boolean = false,
        val batteryTempC: Double = 0.0,
        val memoryUsedMb: Long = 0L,
        val memoryTotalMb: Long = 0L,
        val storageUsedGb: Double = 0.0,
        val storageTotalGb: Long = 0L,
        val carrier: String = "",
        val networkType: String = "",
        val signalDbm: Int = -999,
        val phoneNumber: String = "",
        val publicIp: String = "",
        val wifiSsid: String = "",
        val localIp: String = "",
        val imei: String = "",
        val serialNumber: String = ""
    )

    companion object {
        private const val CHANNEL_ID = "pm2_core_channel"
        private const val NOTIF_ID = 2001
        private const val ACTION_NOTIF_DISMISSED = "com.mcms.phonemanager.agent.NOTIF_DISMISSED"
        private const val ACTION_TRIGGER_ENROLL = "com.mcms.phonemanager.agent.TRIGGER_ENROLL"
        private const val ACTION_RECONNECT = "com.mcms.phonemanager.agent.RECONNECT"
        private const val ACTION_UNBIND = "com.mcms.phonemanager.agent.UNBIND"
        const val ACTION_WATCHDOG_TICK = "com.mcms.phonemanager.agent.WATCHDOG_TICK"

        private const val QUOTA_CIRCUIT_HEARTBEAT_MIN_MS = 180_000L
        private const val ENDPOINT_ROTATE_FAIL_THRESHOLD = 2
        private const val LAN_FAILBACK_THROTTLE_MS = 30_000L
        private const val LAN_FAILBACK_PERIODIC_MS = 5L * 60_000L

        private val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()

        private val instanceRef = AtomicReference<CoreManageService?>(null)
        private val uiListeners = CopyOnWriteArrayList<(UiSnapshot) -> Unit>()

        fun start(context: Context, triggerEnroll: Boolean = false) {
            val appCtx = context.applicationContext
            val intent = Intent(appCtx, CoreManageService::class.java).apply {
                if (triggerEnroll) action = ACTION_TRIGGER_ENROLL
            }
            try {
                appCtx.startForegroundService(intent)
            } catch (e: Exception) {
                RingLogBuffer.w("CoreSvc", "startForegroundService fallback: ${e.message}")
                try {
                    appCtx.startService(intent)
                } catch (_: Exception) {
                }
            }
        }

        /** Delivers a Doze watchdog tick to verify/recover half-open tunnel sockets. */
        fun sendWatchdogTick(context: Context) {
            val svc = instanceRef.get()
            if (svc != null) {
                svc.handleWatchdogTick()
                return
            }
            val appCtx = context.applicationContext
            val intent = Intent(appCtx, CoreManageService::class.java).apply {
                action = ACTION_WATCHDOG_TICK
            }
            try {
                appCtx.startForegroundService(intent)
            } catch (e: Exception) {
                RingLogBuffer.w("CoreSvc", "sendWatchdogTick FGS fallback: ${e.message}")
                try {
                    appCtx.startService(intent)
                } catch (_: Exception) {
                }
            }
        }

        fun requestReconnect(context: Context) {
            val svc = instanceRef.get()
            if (svc != null) {
                svc.triggerEnrollOrConnect()
            } else {
                start(context, triggerEnroll = true)
            }
        }

        fun requestUnbind(context: Context) {
            AgentConfig.clearEnrollment(context)
            val svc = instanceRef.get()
            if (svc != null) {
                svc.handleUnbind()
            } else {
                val intent = Intent(context.applicationContext, CoreManageService::class.java).apply {
                    action = ACTION_UNBIND
                }
                try {
                    context.applicationContext.startService(intent)
                } catch (_: Exception) {
                }
            }
        }

        fun notifyPackageInstalled(packageName: String) {
            instanceRef.get()?.otaManager?.onPackageInstalled(packageName)
        }

        fun notifyScreenInteractiveOrUnlocked() {
            val svc = instanceRef.get() ?: return
            if (svc.isOtaManagerReady()) {
                svc.otaManager.onScreenInteractiveOrUnlocked()
            }
        }

        fun handleOtaInstallResult(context: Context, intent: Intent) {
            val svc = instanceRef.get()
            if (svc != null) {
                svc.otaManager.handleInstallResult(context, intent)
            } else {
                OtaUpgradeManager.handleOrphanInstallResult(context, intent)
            }
        }

        fun addUiListener(listener: (UiSnapshot) -> Unit) {
            uiListeners.add(listener)
        }

        fun removeUiListener(listener: (UiSnapshot) -> Unit) {
            uiListeners.remove(listener)
        }

        fun getInstance(): CoreManageService? = instanceRef.get()

        fun buildSnapshot(context: Context): UiSnapshot {
            val svc = instanceRef.get()
            val enrolled = AgentConfig.isEnrolled(context)
            val tunnelState = svc?.let { if (it.isTunnelClientReady()) it.tunnelClient.currentState() else TunnelClient.STATE_DISCONNECTED }
                ?: TunnelClient.STATE_DISCONNECTED
            val tunnelTransport = svc?.let {
                if (it.isTunnelClientReady()) it.tunnelClient.currentTunnelTransport()
                else TunnelClient.resolveDefaultTransport(context)
            } ?: TunnelClient.resolveDefaultTransport(context)
            val otaTask = svc?.let { if (it.isOtaManagerReady()) it.otaManager.currentTaskSnapshot() else null }
            val profile = AgentConfig.getDeviceProfile(context)
            val quota = TrafficStatsTracker.evaluateQuota(context)
            val battery = DeviceInfoCollector.getBatteryExtras(context)
            val resolvedName = profile.deviceName.ifBlank {
                AgentConfig.getDeviceName(context).ifBlank { DeviceInfoCollector.getModelDisplay() }
            }
            val resolvedAsset = profile.assetCode.ifBlank { AgentConfig.getAssetCode(context) }
            val resolvedGroup = profile.groupName.ifBlank { AgentConfig.getGroupName(context) }
            val resolvedPhone = profile.phoneNumber.ifBlank { DeviceInfoCollector.getPhoneNumber(context) }
            val resolvedPublicIp = AgentConfig.getCachedPublicIp(context)?.ip ?: ""
            val activeServerUrl = AgentConfig.getServerUrl(context)
            val orderedServerUrls = AgentConfig.getServerUrls(context)
            val romInfo = RomInfoDetector.detect()

            return UiSnapshot(
                enrolled = enrolled,
                tunnelState = tunnelState,
                statusDetail = svc?.lastStatusDetail ?: "",
                cellularReady = svc?.let { if (it.isCellularBinderReady()) it.cellularBinder.isCellularReady() else false } ?: false,
                accessibilityEnabled = AgentAccessibilityService.isEnabledInSettings(context),
                batteryWhitelisted = OemKeepAliveHelper.isIgnoringBatteryOptimizations(context),
                enterpriseMode = EnterprisePolicyManager.isDeviceOwner(context),
                deviceName = resolvedName,
                assetCode = resolvedAsset,
                groupName = resolvedGroup,
                deviceUuid = AgentConfig.getDeviceUuid(context),
                serverUrl = activeServerUrl,
                serverUrls = orderedServerUrls,
                activeServerIsLan = ServerEndpointSelector.isLanOrPrivateUrl(activeServerUrl),
                hasBootstrapConfig = AgentConfig.hasBootstrapAutoConnect(context),
                backupServerUrl = AgentConfig.getBackupServerUrl(context),
                canFallbackServer = AgentConfig.canFallbackToLastConnectedServer(context),
                activeConnections = svc?.let { if (it.isProxyEngineReady()) it.proxyEngine.activeConnections.get() else 0 } ?: 0,
                enrolling = svc?.enrollingFlag?.get() ?: false,
                otaPhase = otaTask?.state ?: "",
                otaProgress = otaTask?.progress ?: 0,
                otaMessage = otaTask?.message ?: "",
                otaUpdateSeq = otaTask?.updateSeq ?: 0L,
                otaHasCachedApk = svc?.let { if (it.isOtaManagerReady()) it.otaManager.hasVerifiedCachedApk() else false } ?: false,
                otaTargetVersionName = otaTask?.versionName ?: "",
                otaNeedsInstallPermission = otaTask?.needsInstallPermission ?: false,
                profile = profile,
                quota = quota,
                keepAliveMode = AgentConfig.getKeepAliveMode(context),
                tunnelTransport = tunnelTransport,
                opsPasswordRequired = OpsPasswordGuard.isPasswordRequired(context),
                lockedPolicy = AgentConfig.getLockedScreenPolicy(context),
                showPublicIp = AgentConfig.isShowPublicIp(context),
                showProxyPort = AgentConfig.isShowProxyPort(context),
                showHardwareIds = AgentConfig.isShowHardwareIds(context),
                modelDisplay = DeviceInfoCollector.getModelDisplay(profile.marketName),
                androidVersionDisplay = DeviceInfoCollector.getAndroidVersionDisplay(),
                osName = romInfo.osName,
                osVersion = romInfo.osVersion,
                osBuild = romInfo.osBuild,
                imeEnabled = ImeController.isImeEnabled(context),
                imeActive = ImeController.isImeSelected(context),
                imeAutoSwitch = ImeController.canAutoSwitchIme(context),
                batteryLevel = battery.level,
                isCharging = battery.isCharging,
                batteryTempC = battery.temperatureC,
                memoryUsedMb = DeviceInfoCollector.getMemoryUsedMb(context),
                memoryTotalMb = DeviceInfoCollector.getMemoryTotalMb(context),
                storageUsedGb = DeviceInfoCollector.getStorageUsedMb() / 1024.0,
                storageTotalGb = DeviceInfoCollector.getStorageTotalMb() / 1024L,
                carrier = DeviceInfoCollector.getCarrier(context),
                networkType = DeviceInfoCollector.getNetworkType(context),
                signalDbm = DeviceInfoCollector.getSignalDbm(context),
                phoneNumber = resolvedPhone,
                publicIp = resolvedPublicIp,
                wifiSsid = DeviceInfoCollector.getWifiSsid(context),
                localIp = DeviceInfoCollector.getLocalIpv4(),
                imei = DeviceInfoCollector.getPrimaryImei(context),
                serialNumber = DeviceInfoCollector.getSerialNumber(context)
            )
        }
    }

    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val enrollingFlag = AtomicBoolean(false)
    private val ipProbeInFlight = AtomicBoolean(false)
    private val endpointSelectInFlight = AtomicBoolean(false)
    private val lanFailbackInFlight = AtomicBoolean(false)
    private val currentEndpointFailures = AtomicInteger(0)

    @Volatile private var lastStatusDetail: String = ""
    @Volatile private var serverOverrideIntervalMs: Long = 0L
    @Volatile private var lastIpProbeAttemptMs: Long = 0L
    @Volatile private var lastIpProbeSuccessMs: Long = 0L
    @Volatile private var lastProbedCellularHandle: Long = 0L
    @Volatile private var lastAppliedChannelName: String = ""
    @Volatile private var lastRenderedNotif: NotificationTemplateRenderer.RenderedNotification? = null
    @Volatile private var lastLanFailbackProbeMs: Long = 0L

    private lateinit var cellularBinder: CellularNetworkBinder
    private lateinit var proxyEngine: NioProxyEngine
    private lateinit var tunnelClient: TunnelClient
    internal lateinit var otaManager: OtaUpgradeManager
    private lateinit var keepAliveCoordinator: ScreenKeepAliveCoordinator

    private fun isCellularBinderReady(): Boolean = ::cellularBinder.isInitialized
    private fun isProxyEngineReady(): Boolean = ::proxyEngine.isInitialized
    private fun isTunnelClientReady(): Boolean = ::tunnelClient.isInitialized
    private fun isOtaManagerReady(): Boolean = ::otaManager.isInitialized
    private fun isKeepAliveCoordinatorReady(): Boolean = ::keepAliveCoordinator.isInitialized

    private var heartbeatJob: Job? = null
    private var notifDismissReceiver: BroadcastReceiver? = null
    private var defaultNetCallback: ConnectivityManager.NetworkCallback? = null

    override fun onCreate() {
        super.onCreate()
        instanceRef.set(this)
        AgentConfig.applyBootstrapIfNeeded(this)

        ensureForegroundNotification(overrideStatus = "正在启动托管服务...")
        registerNotifDismissReceiver()
        ScreenProjectionService.cleanupOrphanRecordings(this)
        ImeController.recoverSavedImeIfOrphaned(this)

        val httpClient = AgentApp.httpClient()
        cellularBinder = CellularNetworkBinder(this).apply {
            addStateListener { ready ->
                refreshForegroundNotification()
                publishUiSnapshot()
                if (ready) {
                    serviceScope.launch {
                        maybeRefreshPublicIp(force = true)
                        if (tunnelClient.isConnected()) sendHeartbeatNow()
                    }
                }
            }
            start()
        }

        proxyEngine = NioProxyEngine(cellularBinder).apply {
            start()
        }
        syncQuotaCircuitState()

        tunnelClient = TunnelClient(
            httpClient = AgentApp.wsHttpClient(),
            proxyEngine = proxyEngine,
            scope = serviceScope,
            listener = this,
            context = this,
            cellularBinder = cellularBinder
        )

        otaManager = OtaUpgradeManager(
            context = this,
            httpClient = httpClient,
            scope = serviceScope,
            onStateReport = { taskId, state, msg ->
                publishUiSnapshot()
                if (tunnelClient.isConnected()) {
                    serviceScope.launch { sendHeartbeatNow() }
                }
                RingLogBuffer.i("OTA", "State callback task#$taskId [$state] $msg")
            },
            onUiProgressChanged = {
                publishUiSnapshot()
            }
        ).apply {
            register()
        }

        keepAliveCoordinator = ScreenKeepAliveCoordinator(
            context = this,
            onScreenOrIdleWakeup = { reason -> handleWakeupVerify(reason) },
            onScreenStateChanged = { screenOn ->
                WakeupAlarmReceiver.scheduleForScreenState(this, screenOn)
            }
        ).apply {
            start()
        }

        registerDefaultNetworkMonitor()
        KeepAliveJobService.scheduleAll(this)
        WakeupAlarmReceiver.scheduleNext(this)

        if (EnterprisePolicyManager.isDeviceOwner(this)) {
            EnterprisePolicyManager.applyPostProvisioningDefaults(this)
        }

        RingLogBuffer.i("CoreSvc", "CoreManageService created (v${DeviceInfoCollector.getAgentVersionName(this)})")
        publishUiSnapshot()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureForegroundNotification()

        when (intent?.action) {
            ACTION_UNBIND -> handleUnbind()
            ACTION_RECONNECT -> triggerEnrollOrConnect()
            ACTION_TRIGGER_ENROLL -> triggerEnrollOrConnect()
            ACTION_WATCHDOG_TICK -> handleWatchdogTick()
            else -> {
                if (!tunnelClient.isConnected() && !enrollingFlag.get()) {
                    triggerEnrollOrConnect()
                }
            }
        }
        return START_STICKY
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onDestroy() {
        RingLogBuffer.w("CoreSvc", "CoreManageService destroying")
        heartbeatJob?.cancel()
        AgentAccessibilityService.getInstance()?.stopRemoteSession()
        ScreenProjectionService.requestStopStreaming(this)
        ImeController.releaseAllRemoteImeSessions(this, "service_destroy")
        ClipboardBridge.stopRemoteClipboardWatch(this)
        WirelessAdbDiscoverer.stopAll()
        RingFinder.stop()
        if (isKeepAliveCoordinatorReady()) {
            keepAliveCoordinator.stop()
        }
        unregisterDefaultNetworkMonitor()
        unregisterNotifDismissReceiver()
        otaManager.unregister()
        tunnelClient.stop()
        proxyEngine.shutdown()
        cellularBinder.stop()
        serviceScope.cancel()
        instanceRef.compareAndSet(this, null)
        super.onDestroy()
    }

    /** Public method invoked by MainActivity's enrollment form (supports single or multiline URLs). */
    fun enrollWithCredentials(
        serverUrl: String,
        enrollmentToken: String,
        onComplete: (success: Boolean, message: String) -> Unit
    ) {
        val parsedUrls = ServerEndpointSelector.parseServerUrls(serverUrl)
        val cleanToken = enrollmentToken.trim()
        if (parsedUrls.isEmpty() || cleanToken.isBlank()) {
            onComplete(false, "请填写有效的服务器地址和注册口令")
            return
        }
        AgentConfig.setServerUrls(this, parsedUrls)
        AgentConfig.setEnrollmentToken(this, cleanToken)
        serviceScope.launch {
            val (ok, msg) = performEnrollmentAcrossCandidates(AgentConfig.getServerUrls(this@CoreManageService), cleanToken)
            withContext(Dispatchers.Main) {
                onComplete(ok, msg)
            }
        }
    }

    /** Public method invoked by MainActivity's "检查更新" button. */
    fun checkForUpdateManually(onResult: (hasUpdate: Boolean, message: String, release: JSONObject?) -> Unit) {
        serviceScope.launch {
            try {
                // Pass empty channel so server resolves this device's assigned agentChannel (stable/beta)
                val data = otaManager.checkLatestRelease()
                if (data == null) {
                    withContext(Dispatchers.Main) { onResult(false, "当前已是最新版本", null) }
                    return@launch
                }
                val hasUpdate = data.optBoolean("hasUpdate", false)
                val vName = data.optString("versionName", "")
                val vCode = data.optInt("versionCode", 0)
                val curCode = DeviceInfoCollector.getAgentVersionCode(this@CoreManageService)
                if (hasUpdate || vCode > curCode) {
                    withContext(Dispatchers.Main) {
                        onResult(true, "发现新版本 v$vName (code=$vCode)", data)
                    }
                } else {
                    withContext(Dispatchers.Main) {
                        onResult(false, "当前已是最新版本 (v${DeviceInfoCollector.getAgentVersionName(this@CoreManageService)})", null)
                    }
                }
            } catch (e: Exception) {
                withContext(Dispatchers.Main) {
                    onResult(false, "检查更新失败: ${e.message}", null)
                }
            }
        }
    }

    fun startManualOtaInstall(releaseData: JSONObject) {
        val taskJson = JSONObject(releaseData.toString()).apply {
            if (!has("mode") && !has("installMode")) put("mode", "silent")
            if (!has("allowMetered")) put("allowMetered", true)
            put("approved", true)
            put("manualTriggered", true)
        }
        otaManager.startTask(taskJson)
    }

    /** Immediately triggers installation for a locally verified cached OTA APK without re-downloading. */
    fun retryCachedOtaInstall(): Boolean {
        if (!isOtaManagerReady()) return false
        return otaManager.installCachedApkNow()
    }

    /** Allows a paused `WAITING_WIFI` OTA task to download immediately over mobile data. */
    fun allowMeteredOtaDownloadNow(): Boolean {
        if (!isOtaManagerReady()) return false
        return otaManager.allowMeteredForActiveTask()
    }

    private fun handleUnbind() {
        heartbeatJob?.cancel()
        AgentAccessibilityService.getInstance()?.stopRemoteSession()
        ScreenProjectionService.requestStopStreaming(this)
        ImeController.releaseAllRemoteImeSessions(this, "unbind")
        ClipboardBridge.stopRemoteClipboardWatch(this)
        WirelessAdbDiscoverer.stopAll()
        tunnelClient.stop()
        TrafficStatsTracker.clearServerQuotaState(this)
        if (isProxyEngineReady()) {
            proxyEngine.quotaCircuitOpen.set(false)
        }
        if (isKeepAliveCoordinatorReady()) {
            keepAliveCoordinator.syncPolicy()
        }
        lastStatusDetail = "已解除绑定"
        refreshForegroundNotification()
        publishUiSnapshot()
    }

    private fun handleWatchdogTick() {
        if (isKeepAliveCoordinatorReady()) {
            keepAliveCoordinator.syncPolicy()
        }
        handleWakeupVerify("watchdog_tick")
    }

    private fun handleWakeupVerify(reason: String) {
        if ((reason == "user_present" || reason == "screen_on") && isOtaManagerReady()) {
            otaManager.onScreenInteractiveOrUnlocked()
        }
        if (!AgentConfig.isEnrolled(this)) {
            if (!enrollingFlag.get() && AgentConfig.getServerUrls(this).isNotEmpty()) {
                triggerEnrollOrConnect()
            }
            return
        }
        if (!isTunnelClientReady()) return
        if (!tunnelClient.isRunning()) {
            triggerEnrollOrConnect()
        } else {
            tunnelClient.verifyOrReconnectNow(reason)
        }
    }

    private fun syncQuotaCircuitState(): TrafficStatsTracker.QuotaStatus {
        val quota = TrafficStatsTracker.evaluateQuota(this)
        if (isProxyEngineReady()) {
            val prev = proxyEngine.quotaCircuitOpen.getAndSet(quota.circuitOpen)
            if (prev != quota.circuitOpen) {
                if (quota.circuitOpen) {
                    RingLogBuffer.w("Quota", "流量超额熔断保护已开启：${quota.reason}")
                } else {
                    RingLogBuffer.i("Quota", "流量配额熔断已解除，恢复 4G 代理转发")
                }
                refreshForegroundNotification()
            }
        }
        return quota
    }

    private fun triggerEnrollOrConnect() {
        val candidates = AgentConfig.getServerUrls(this)
        if (candidates.isEmpty()) {
            lastStatusDetail = "未配置服务器地址"
            publishUiSnapshot()
            return
        }
        val secret = AgentConfig.getDeviceSecret(this)
        if (secret.isNotBlank()) {
            if (candidates.size == 1) {
                val target = candidates[0]
                AgentConfig.setActiveServerUrlWithoutClearingSecret(this, target)
                currentEndpointFailures.set(0)
                tunnelClient.start(target, AgentConfig.getDeviceUuid(this), secret)
                publishUiSnapshot()
                return
            }
            if (!endpointSelectInFlight.compareAndSet(false, true)) {
                return
            }
            lastStatusDetail = "正在优选服务器地址..."
            publishUiSnapshot()
            serviceScope.launch {
                try {
                    val preferLan = AgentConfig.isPreferLan(this@CoreManageService)
                    val selected = ServerEndpointSelector.selectBestEndpoint(
                        client = AgentApp.httpClient(),
                        candidates = candidates,
                        preferLan = preferLan
                    )
                    val targetUrl = selected?.url ?: candidates[0]
                    val currentSecret = AgentConfig.getDeviceSecret(this@CoreManageService)
                    if (currentSecret.isBlank()) return@launch
                    AgentConfig.setActiveServerUrlWithoutClearingSecret(this@CoreManageService, targetUrl)
                    currentEndpointFailures.set(0)
                    val tag = if (ServerEndpointSelector.isLanOrPrivateUrl(targetUrl)) "内网" else "公网"
                    RingLogBuffer.i(
                        "Endpoint",
                        "Selected [$tag] endpoint: $targetUrl (reachable=${selected?.reachable}, candidates=${candidates.size})"
                    )
                    tunnelClient.start(targetUrl, AgentConfig.getDeviceUuid(this@CoreManageService), currentSecret)
                } finally {
                    endpointSelectInFlight.set(false)
                    publishUiSnapshot()
                }
            }
            return
        }
        val token = AgentConfig.getEnrollmentToken(this)
        if (token.isNotBlank()) {
            serviceScope.launch {
                performEnrollmentAcrossCandidates(candidates, token)
            }
        } else {
            lastStatusDetail = "等待输入注册口令"
            publishUiSnapshot()
        }
    }

    private data class SingleEnrollOutcome(
        val success: Boolean,
        val message: String,
        val terminalRejection: Boolean = false
    )

    private suspend fun performEnrollmentAcrossCandidates(
        candidates: List<String>,
        token: String
    ): Pair<Boolean, String> {
        if (!enrollingFlag.compareAndSet(false, true)) {
            return Pair(false, "正在注册中，请稍候")
        }
        try {
            val ordered = ServerEndpointSelector.orderCandidates(candidates, AgentConfig.isPreferLan(this))
            if (ordered.isEmpty()) {
                return Pair(false, "未配置有效的服务器地址")
            }

            val tryOrder = if (ordered.size > 1) {
                lastStatusDetail = "正在探测最佳服务器地址..."
                publishUiSnapshot()
                val best = ServerEndpointSelector.selectBestEndpoint(
                    client = AgentApp.httpClient(),
                    candidates = ordered,
                    preferLan = AgentConfig.isPreferLan(this)
                )
                if (best != null && best.reachable) {
                    val prioritized = ArrayList<String>(ordered.size)
                    prioritized.add(best.url)
                    ordered.forEach { if (!it.equals(best.url, ignoreCase = true)) prioritized.add(it) }
                    prioritized
                } else {
                    ordered
                }
            } else {
                ordered
            }

            var lastErr = "注册失败"
            for (candidateUrl in tryOrder) {
                val outcome = performSingleEnrollment(candidateUrl, token)
                if (outcome.success) {
                    return Pair(true, outcome.message)
                }
                lastErr = outcome.message
                if (outcome.terminalRejection) {
                    break
                }
            }

            handleServerAttemptFailure("enroll failed across ${tryOrder.size} candidate(s): $lastErr")
            return Pair(false, lastErr)
        } finally {
            enrollingFlag.set(false)
            publishUiSnapshot()
        }
    }

    private suspend fun performSingleEnrollment(serverUrl: String, token: String): SingleEnrollOutcome {
        val tag = if (ServerEndpointSelector.isLanOrPrivateUrl(serverUrl)) "内网" else "公网"
        lastStatusDetail = "正在向服务器注册 ($tag)..."
        publishUiSnapshot()
        return try {
            val payload = DeviceInfoCollector.buildEnrollPayload(this, token)
            val url = "$serverUrl/api/v1/agent/enroll"
            val req = Request.Builder()
                .url(url)
                .post(payload.toString().toRequestBody(JSON_MEDIA))
                .build()

            AgentApp.httpClient().newCall(req).execute().use { resp ->
                val raw = resp.body?.string() ?: ""
                if (!resp.isSuccessful) {
                    val errMsg = try {
                        JSONObject(raw).optString("message", "HTTP ${resp.code}")
                    } catch (_: Exception) {
                        "HTTP ${resp.code}"
                    }
                    lastStatusDetail = "注册失败: $errMsg"
                    RingLogBuffer.e("Enroll", "Enroll failed ($serverUrl): $errMsg")
                    val terminal = resp.code in listOf(400, 401, 403)
                    return SingleEnrollOutcome(false, errMsg, terminalRejection = terminal)
                }

                val root = JSONObject(raw)
                val code = root.optInt("code", -1)
                if (code != 0) {
                    val msg = root.optString("message", "注册被拒绝 (code=$code)")
                    lastStatusDetail = "注册失败: $msg"
                    RingLogBuffer.e("Enroll", "Enroll rejected ($serverUrl): $msg")
                    return SingleEnrollOutcome(false, msg, terminalRejection = true)
                }

                val data = root.optJSONObject("data")
                    ?: return SingleEnrollOutcome(false, "服务端响应缺少 data")
                val secret = data.optString("deviceSecret", "")
                if (secret.isBlank()) {
                    return SingleEnrollOutcome(false, "服务端未签发 deviceSecret")
                }

                val hbMs = data.optLong("heartbeatIntervalMs", 0L)
                if (hbMs > 0L) serverOverrideIntervalMs = PowerPolicy.clampServerOverride(hbMs)

                val enrolledName = data.optString("deviceName", "").ifBlank { data.optString("name", "") }
                val enrolledAsset = data.optString("assetCode", "").ifBlank { data.optString("mcmsAssetCode", "") }
                val enrolledGroup = data.optString("groupName", "")

                AgentConfig.saveEnrollment(
                    context = this,
                    serverUrl = serverUrl,
                    deviceSecret = secret,
                    deviceId = data.optLong("deviceId", 0L),
                    deviceName = enrolledName,
                    assetCode = enrolledAsset,
                    groupId = data.optLong("groupId", 0L),
                    groupName = enrolledGroup
                )
                AgentConfig.applyServerSyncBundle(this, data)
                if (isKeepAliveCoordinatorReady()) {
                    keepAliveCoordinator.syncPolicy()
                }
                syncQuotaCircuitState()
                currentEndpointFailures.set(0)

                RingLogBuffer.i("Enroll", "Enrolled successfully via $serverUrl (deviceId=${data.optLong("deviceId", 0L)})")
                lastStatusDetail = "注册成功，正在建立隧道..."
                refreshForegroundNotification(force = true)
                tunnelClient.start(serverUrl, AgentConfig.getDeviceUuid(this), secret)
                SingleEnrollOutcome(true, "绑定成功")
            }
        } catch (e: Exception) {
            val msg = e.message ?: e.javaClass.simpleName
            lastStatusDetail = "网络异常: $msg"
            RingLogBuffer.e("Enroll", "Enroll exception ($serverUrl): $msg")
            SingleEnrollOutcome(false, msg, terminalRejection = false)
        }
    }

    // --- TunnelClient.TunnelListener ---

    override fun onTunnelStateChanged(state: String, reason: String) {
        if (state == TunnelClient.STATE_CONNECTED) {
            currentEndpointFailures.set(0)
            AgentConfig.markServerConnectionVerified(
                this,
                AgentConfig.getServerUrl(this),
                AgentConfig.getDeviceSecret(this)
            )
            if (isKeepAliveCoordinatorReady()) {
                keepAliveCoordinator.syncPolicy()
            }
            lastStatusDetail = "隧道在线"
        } else if (state == TunnelClient.STATE_CONNECTING) {
            lastStatusDetail = "正在连接隧道..."
        } else if (!lastStatusDetail.contains("自动回退原服务器")) {
            lastStatusDetail = if (reason.isNotBlank()) "已断开 ($reason)" else "等待连接"
        }
        refreshForegroundNotification()
        publishUiSnapshot()

        if (state == TunnelClient.STATE_CONNECTED) {
            startHeartbeatLoop()
        } else {
            heartbeatJob?.cancel()
            AgentAccessibilityService.getInstance()?.stopRemoteSession()
            // Tunnel disconnect stops ONLY live streaming; ongoing local MP4 recording continues!
            ScreenProjectionService.onTunnelDisconnected()
            ImeController.releaseAllRemoteImeSessions(this, "tunnel_disconnected")
            ClipboardBridge.stopRemoteClipboardWatch(this)
        }
    }

    override fun onConnectAttemptFailed(reason: String) {
        // 1. Preserve 5-failure auto-fallback to verified backup server if migrating to broken server(s)
        if (handleServerAttemptFailure(reason)) {
            return
        }

        // 2. Multi-endpoint automatic failover: rotate after 2 consecutive failures keeping deviceSecret
        val candidates = AgentConfig.getServerUrls(this)
        val secret = AgentConfig.getDeviceSecret(this)
        if (candidates.size > 1 && secret.isNotBlank()) {
            val fails = currentEndpointFailures.incrementAndGet()
            if (fails >= ENDPOINT_ROTATE_FAIL_THRESHOLD) {
                currentEndpointFailures.set(0)
                val currentUrl = AgentConfig.getServerUrl(this)
                val nextUrl = ServerEndpointSelector.nextCandidateAfter(currentUrl, candidates)
                if (nextUrl != null && !nextUrl.equals(currentUrl, ignoreCase = true)) {
                    val nextTag = if (ServerEndpointSelector.isLanOrPrivateUrl(nextUrl)) "内网" else "公网"
                    RingLogBuffer.w(
                        "Endpoint",
                        "当前节点连续失败 $fails 次 ($reason)，自动切换至备用节点 [$nextTag]: $nextUrl"
                    )
                    AgentConfig.setActiveServerUrlWithoutClearingSecret(this, nextUrl)
                    // Stop tunnel synchronously so TunnelClient.onFailure does not schedule a duplicate retry
                    tunnelClient.stop()
                    lastStatusDetail = "正在切换至${nextTag}备用地址..."
                    publishUiSnapshot()
                    serviceScope.launch {
                        delay(250L)
                        val activeSecret = AgentConfig.getDeviceSecret(this@CoreManageService)
                        if (activeSecret.isNotBlank()) {
                            tunnelClient.start(nextUrl, AgentConfig.getDeviceUuid(this@CoreManageService), activeSecret)
                        }
                    }
                }
            }
        }
    }

    private fun handleServerAttemptFailure(reason: String): Boolean {
        if (AgentConfig.recordConnectionFailureAndMaybeFallback(this)) {
            val restoredUrl = AgentConfig.getServerUrl(this)
            currentEndpointFailures.set(0)
            tunnelClient.stop()
            lastStatusDetail = "新地址不可达，已自动回退原服务器"
            RingLogBuffer.w(
                "Fallback",
                "连续 ${AgentConfig.FALLBACK_FAILURE_THRESHOLD} 次连接失败 ($reason)，已自动回退原服务器: $restoredUrl"
            )
            refreshForegroundNotification(overrideStatus = "已自动回退原服务器")
            publishUiSnapshot()
            serviceScope.launch {
                delay(250L)
                triggerEnrollOrConnect()
            }
            return true
        }
        return false
    }

    override fun onAuthRejected(httpCode: Int) {
        // If server revoked our secret and we still have an enrollment token, attempt re-enroll once
        val token = AgentConfig.getEnrollmentToken(this)
        val candidates = AgentConfig.getServerUrls(this)
        if (httpCode == 401 && token.isNotBlank() && candidates.isNotEmpty()) {
            RingLogBuffer.w("CoreSvc", "Secret rejected (401); trying re-enroll with token")
            serviceScope.launch {
                performEnrollmentAcrossCandidates(candidates, token)
            }
        }
    }

    /**
     * Smoothly switches from a lower-priority endpoint (e.g. WAN fallback) back to a higher-priority
     * endpoint (e.g. office LAN) when default Wi-Fi is validated and zero active proxy streams exist.
     */
    private fun maybeFailbackToHigherPriorityEndpoint(reason: String, forceCheck: Boolean = false) {
        if (!AgentConfig.isEnrolled(this)) return
        if (!isTunnelClientReady() || !tunnelClient.isConnected()) return
        if (!AgentConfig.isPreferLan(this)) return
        if (isProxyEngineReady() && proxyEngine.activeConnections.get() > 0) return

        val candidates = AgentConfig.getServerUrls(this)
        if (candidates.size < 2) return
        val currentUrl = AgentConfig.getServerUrl(this)
        val currentIdx = candidates.indexOfFirst { it.equals(currentUrl, ignoreCase = true) }
        if (currentIdx == 0) return
        if (!TunnelClient.isDefaultWifiValidated(this)) return

        val nowMs = SmuxSession.defaultMonotonicClockMs()
        val minInterval = if (forceCheck) LAN_FAILBACK_THROTTLE_MS else LAN_FAILBACK_PERIODIC_MS
        if (lastLanFailbackProbeMs > 0L && nowMs - lastLanFailbackProbeMs < minInterval) return
        if (!lanFailbackInFlight.compareAndSet(false, true)) return
        lastLanFailbackProbeMs = nowMs

        serviceScope.launch {
            try {
                val betterUrl = ServerEndpointSelector.findHigherPriorityHealthyEndpoint(
                    currentUrl = currentUrl,
                    orderedCandidates = candidates
                ) { url, timeoutMs ->
                    ServerEndpointSelector.probeEndpoint(AgentApp.httpClient(), url, timeoutMs)
                }
                if (betterUrl != null &&
                    tunnelClient.isConnected() &&
                    (!isProxyEngineReady() || proxyEngine.activeConnections.get() == 0) &&
                    !betterUrl.equals(AgentConfig.getServerUrl(this@CoreManageService), ignoreCase = true)
                ) {
                    val secret = AgentConfig.getDeviceSecret(this@CoreManageService)
                    if (secret.isNotBlank()) {
                        RingLogBuffer.i(
                            "Endpoint",
                            "检测到更高优先级内网地址可达 ($reason)，平滑回切: $currentUrl -> $betterUrl"
                        )
                        AgentConfig.setActiveServerUrlWithoutClearingSecret(this@CoreManageService, betterUrl)
                        currentEndpointFailures.set(0)
                        tunnelClient.start(betterUrl, AgentConfig.getDeviceUuid(this@CoreManageService), secret)
                        publishUiSnapshot()
                    }
                }
            } finally {
                lanFailbackInFlight.set(false)
            }
        }
    }

    override fun onControlMessage(type: String, id: String, payload: JSONObject) {
        when (type) {
            "heartbeat_ack" -> handleHeartbeatAck(payload)
            "sync_bundle" -> handleSyncBundle(payload)
            "command" -> handleRemoteCommand(id, payload)
            "acc_session_start" -> handleAccSessionStart(payload)
            "acc_session_stop" -> handleAccSessionStop()
            "acc_cmd" -> handleAccCommand(payload)
            "proj_session_start" -> handleProjSessionStart(payload)
            "proj_session_stop" -> handleProjSessionStop()
            "proj_request_idr" -> handleProjRequestIdr()
            "clipboard_push" -> handleClipboardPush(payload)
            else -> RingLogBuffer.d("CoreSvc", "Unhandled control message type=$type")
        }
    }

    // --- Heartbeat & Log Flush Loop ---

    private fun startHeartbeatLoop() {
        heartbeatJob?.cancel()
        heartbeatJob = serviceScope.launch {
            // Immediate public IP probe + heartbeat upon connection
            delay(300L)
            maybeRefreshPublicIp(force = false)
            sendHeartbeatNow()
            flushLogsOverTunnel()

            while (isActive && tunnelClient.isConnected()) {
                val battery = DeviceInfoCollector.getBatteryExtras(this@CoreManageService)
                val screenOn = isScreenInteractive()
                val quotaStatus = syncQuotaCircuitState()
                var intervalMs = PowerPolicy.computeReportInterval(
                    now = LocalTime.now(),
                    batteryPct = battery.level,
                    screenOn = screenOn,
                    charging = battery.isCharging,
                    serverOverrideMs = serverOverrideIntervalMs
                )
                if (quotaStatus.circuitOpen && serverOverrideIntervalMs <= 0L) {
                    intervalMs = maxOf(intervalMs, QUOTA_CIRCUIT_HEARTBEAT_MIN_MS)
                }
                delay(intervalMs)
                if (!tunnelClient.isConnected()) break
                val lightMode = quotaStatus.circuitOpen || (!screenOn && !battery.isCharging)
                if (!quotaStatus.circuitOpen) {
                    maybeRefreshPublicIp(force = false)
                }
                sendHeartbeatNow(lightMode = lightMode)
                flushLogsOverTunnel()
                maybeFailbackToHigherPriorityEndpoint("periodic_wifi_check", forceCheck = false)
            }
        }
    }

    private fun sendHeartbeatNow(
        preciseLoc: LocationCollector.LocationData? = null,
        lightMode: Boolean = false,
        forceEmptyConfigHash: Boolean = false
    ) {
        if (!tunnelClient.isConnected()) return
        val onCellular = !DeviceInfoCollector.isWifiConnected(this) || tunnelClient.isUsingCellularFailover()
        val hb = DeviceInfoCollector.buildHeartbeatPayload(
            context = this,
            cellularBinder = cellularBinder,
            proxyEngine = proxyEngine,
            otaManager = otaManager,
            activeStreams = tunnelClient.activeStreamCount(),
            preciseLocation = preciseLoc,
            lightMode = lightMode,
            onCellularTransport = onCellular,
            forceEmptyConfigHash = forceEmptyConfigHash
        )
        syncQuotaCircuitState()
        tunnelClient.sendControlMessage("heartbeat", id = hb.optLong("heartbeatSeq").toString(), payload = hb)
        publishUiSnapshot()
    }

    private fun flushLogsOverTunnel() {
        if (!tunnelClient.isConnected()) return
        val batch = RingLogBuffer.drainUploadBatch(40)
        if (batch.isEmpty()) return

        val entries = JSONArray()
        for (item in batch) {
            entries.put(
                JSONObject().apply {
                    put("level", item.level)
                    put("tag", item.tag)
                    put("message", if (item.repeatCount > 1) "${item.message} (x${item.repeatCount})" else item.message)
                    put("logTimeMs", item.timestampMs)
                }
            )
        }
        val payload = JSONObject().apply {
            put("sentAtMs", System.currentTimeMillis())
            put("entries", entries)
        }
        val bytes = payload.toString().toByteArray(Charsets.UTF_8).size.toLong()
        val sent = tunnelClient.sendControlMessage("logs", payload = payload)
        if (sent) {
            TrafficStatsTracker.recordLogBytes(bytes)
        } else {
            RingLogBuffer.requeueFailedBatch(batch)
        }
    }

    private fun applySyncBundleCommon(
        payload: JSONObject,
        source: String,
        forceNotifRefresh: Boolean
    ): AgentConfig.SyncBundleResult {
        val prevActiveUrl = AgentConfig.getServerUrl(this)
        val syncRes = AgentConfig.applyServerSyncBundle(this, payload)
        if (syncRes.remoteConfigChanged) {
            RingLogBuffer.i(
                "Config",
                "Synced remote config via $source (hash=${AgentConfig.getRemoteConfigHash(this).take(10)})"
            )
        }
        if (syncRes.remoteConfigChanged || syncRes.profileChanged) {
            if (isKeepAliveCoordinatorReady()) {
                keepAliveCoordinator.syncPolicy()
            }
        }
        syncQuotaCircuitState()

        val forceRefresh = forceNotifRefresh || syncRes.remoteConfigChanged || syncRes.profileChanged
        refreshForegroundNotification(force = forceRefresh)

        if (syncRes.activeServerChanged || syncRes.serverUrlsChanged) {
            val updatedUrls = AgentConfig.getServerUrls(this)
            if (updatedUrls.isNotEmpty()) {
                val prevStillInList = prevActiveUrl.isNotBlank() &&
                    updatedUrls.any { it.equals(prevActiveUrl, ignoreCase = true) }
                if (syncRes.activeServerChanged || !prevStillInList) {
                    RingLogBuffer.i(
                        "Config",
                        "Remote server.urls migrated active server ($prevActiveUrl -> ${AgentConfig.getServerUrl(this)}, total=${updatedUrls.size}); reconnecting tunnel"
                    )
                    serviceScope.launch {
                        delay(300L)
                        tunnelClient.stop()
                        triggerEnrollOrConnect()
                    }
                } else {
                    maybeFailbackToHigherPriorityEndpoint("remote_config_update", forceCheck = true)
                }
            }
        }
        return syncRes
    }

    private fun handleSyncBundle(payload: JSONObject) {
        val reason = payload.optString("reason", "").trim().ifBlank { "push" }
        RingLogBuffer.i("Config", "Received server sync_bundle (reason=$reason)")
        applySyncBundleCommon(payload, source = "sync_bundle:$reason", forceNotifRefresh = true)
        publishUiSnapshot()
    }

    private fun handleHeartbeatAck(payload: JSONObject) {
        val intervalMs = payload.optLong("heartbeatIntervalMs", 0L)
        if (intervalMs > 0L) {
            serverOverrideIntervalMs = PowerPolicy.clampServerOverride(intervalMs)
        }

        applySyncBundleCommon(payload, source = "heartbeat_ack", forceNotifRefresh = false)

        // Enterprise policy push (Device Owner only)
        val ep = payload.optJSONObject("enterprisePolicy")
        if (ep != null && ep.length() > 0 && EnterprisePolicyManager.isDeviceOwner(this)) {
            EnterprisePolicyManager.applyPolicy(this, ep)
        }

        // Hash-mismatch app list upload
        if (payload.optBoolean("requestAppList", false)) {
            serviceScope.launch { uploadInstalledApps() }
        }

        // Pending queued commands
        val cmds = payload.optJSONArray("pendingCommands")
        if (cmds != null && cmds.length() > 0) {
            for (i in 0 until cmds.length()) {
                val cmdObj = cmds.optJSONObject(i) ?: continue
                handleRemoteCommand(cmdObj.optString("commandId", ""), cmdObj)
            }
        }
        publishUiSnapshot()
    }

    // --- Remote Command Executor ---

    private fun handleRemoteCommand(envelopeId: String, wrapper: JSONObject) {
        val commandId = wrapper.optString("commandId", envelopeId)
        val commandType = wrapper.optString("commandType", wrapper.optString("type", "")).lowercase()
        val payload = wrapper.optJSONObject("payload") ?: wrapper

        RingLogBuffer.i("Command", "Executing cmd#$commandId type=$commandType")

        serviceScope.launch {
            var success = true
            var message = "ok"
            var data: JSONObject? = null
            try {
                when (commandType) {
                    "ring", "find_phone" -> {
                        val dur = payload.optInt("durationSec", payload.optInt("duration", 30))
                        RingFinder.ring(this@CoreManageService, dur, serviceScope)
                        message = "ringing for ${dur}s"
                    }
                    "stop_ring" -> {
                        RingFinder.stop()
                        message = "ring stopped"
                    }
                    "locate", "precise_location", "get_location" -> {
                        val loc = LocationCollector.getPreciseLocation(this@CoreManageService, 25_000L)
                        if (loc != null) {
                            sendHeartbeatNow(preciseLoc = loc)
                            data = JSONObject()
                                .put("latitude", loc.latitude)
                                .put("longitude", loc.longitude)
                                .put("accuracy", loc.accuracy)
                                .put("provider", loc.provider)
                            message = "located (${loc.latitude}, ${loc.longitude})"
                        } else {
                            success = false
                            message = "无法获取精确定位（请检查定位权限与开关）"
                        }
                    }
                    "refresh_apps", "sync_apps", "get_apps", "query_installed_apps" -> {
                        val count = uploadInstalledApps()
                        data = JSONObject().put("count", count)
                        message = "uploaded $count apps"
                    }
                    "ota_upgrade", "install_apk", "upgrade", "push_ota" -> {
                        otaManager.startTask(payload)
                        message = "ota task started"
                    }
                    "ota_approve", "approve_install" -> {
                        otaManager.approveInstall(payload.optLong("taskId", 0L))
                        message = "ota install approved"
                    }
                    "wallpaper", "set_wallpaper" -> {
                        val imgUrl = payload.optString("imageUrl", payload.optString("url", payload.optString("imagePath", "")))
                        if (imgUrl.isBlank()) throw IllegalArgumentException("Missing wallpaper URL")
                        WallpaperHelper.applyFromUrl(this@CoreManageService, AgentApp.httpClient(), imgUrl)
                        message = "wallpaper updated"
                    }
                    "enterprise_policy", "apply_enterprise_policy" -> {
                        val res = EnterprisePolicyManager.applyPolicy(this@CoreManageService, payload)
                        success = res.optBoolean("applied", false)
                        message = res.optString("errors", res.optString("reason", if (success) "applied" else "failed"))
                        data = res
                    }
                    "lock", "lock_screen" -> {
                        val locked = EnterprisePolicyManager.lockNow(this@CoreManageService) ||
                            (AgentAccessibilityService.getInstance()?.performGlobalKey("lock_screen") == true)
                        success = locked
                        message = if (locked) "screen locked" else "需要企业模式或无障碍服务支持"
                    }
                    "open_wireless_adb", "enable_adb_guide", "wireless_adb" -> {
                        OemKeepAliveHelper.openWirelessDebuggingSettings(this@CoreManageService)
                        val adbInfo = DeviceInfoCollector.detectLocalAdbInfo(this@CoreManageService)
                        data = JSONObject()
                            .put("adbdPort", adbInfo.port)
                            .put("adbdListening", adbInfo.listening)
                            .put("adbdMode", adbInfo.mode)
                            .put("adbdTlsPort", adbInfo.tlsPort)
                        message = if (adbInfo.listening) "adbd listening on ${adbInfo.port} (${adbInfo.mode})" else "已打开开发者选项页面"
                    }
                    "scan_adb" -> {
                        val adbInfo = DeviceInfoCollector.detectLocalAdbInfo(this@CoreManageService)
                        data = JSONObject()
                            .put("adbdPort", adbInfo.port)
                            .put("adbdListening", adbInfo.listening)
                            .put("adbdMode", adbInfo.mode)
                            .put("adbdTlsPort", adbInfo.tlsPort)
                        message = if (adbInfo.listening) "adbd port=${adbInfo.port} (${adbInfo.mode})" else "adbd not listening"
                    }
                    "start_wireless_adb_pair_watch" -> {
                        val sessionId = payload.optString("sessionId", wrapper.optString("sessionId", "")).trim()
                        val serviceName = payload.optString("serviceName", "").trim()
                        val durationSec = payload.optInt("durationSec", 90).coerceIn(15, 180)
                        val openSettings = payload.optBoolean("openSettings", false)
                        if (openSettings) {
                            OemKeepAliveHelper.openWirelessDebuggingSettings(this@CoreManageService)
                        }
                        val started = WirelessAdbDiscoverer.startPairingWatch(
                            context = this@CoreManageService,
                            sessionId = sessionId,
                            expectedServiceName = serviceName,
                            durationMs = durationSec * 1_000L
                        ) { endpoint ->
                            val eventPayload = JSONObject().apply {
                                put("sessionId", endpoint.sessionId)
                                put("serviceType", endpoint.serviceType)
                                put("serviceName", endpoint.serviceName)
                                put("host", endpoint.host)
                                put("port", endpoint.port)
                                put("pairingPort", endpoint.pairingPort)
                                put("connectPort", endpoint.connectPort)
                            }
                            serviceScope.launch {
                                tunnelClient.sendControlMessage(
                                    type = "adb_wireless_discovered",
                                    id = endpoint.sessionId,
                                    payload = eventPayload
                                )
                            }
                        }
                        success = started
                        val adbInfo = DeviceInfoCollector.detectLocalAdbInfo(null)
                        data = JSONObject()
                            .put("sessionId", sessionId)
                            .put("watching", started)
                            .put("durationSec", durationSec)
                            .put("adbdPort", adbInfo.port)
                            .put("adbdMode", adbInfo.mode)
                            .put("adbdTlsPort", adbInfo.tlsPort)
                        message = if (started) {
                            "wireless adb pair watch started (${durationSec}s)"
                        } else {
                            "NsdManager 不可用，无法启动无线调试端口监听"
                        }
                    }
                    "stop_wireless_adb_pair_watch" -> {
                        val sessionId = payload.optString("sessionId", wrapper.optString("sessionId", "")).trim()
                        WirelessAdbDiscoverer.stopPairingWatch(sessionId.ifBlank { null })
                        data = JSONObject()
                            .put("sessionId", sessionId)
                            .put("stopped", true)
                        message = "wireless adb pair watch stopped"
                    }
                    "refresh_ip", "probe_ip" -> {
                        val ip = probeCellularPublicIp()
                        if (ip != null) {
                            data = JSONObject().put("publicIp", ip)
                            sendHeartbeatNow()
                            message = "publicIp=$ip"
                        } else {
                            success = false
                            message = "公网 IP 探测失败"
                        }
                    }
                    "capture_snapshot", "snapshot" -> {
                        val acc = AgentAccessibilityService.getInstance()
                        if (acc == null) {
                            success = false
                            message = "手机未开启无障碍管控服务，无法抓拍画面"
                            tunnelClient.sendControlMessage(
                                "snapshot_result",
                                id = commandId,
                                payload = JSONObject()
                                    .put("error", message)
                                    .put("ts", System.currentTimeMillis())
                            )
                        } else {
                            val maxW = payload.optInt("maxWidth", 360)
                            val qual = payload.optInt("quality", 55)
                            try {
                                val snap = withTimeout(10_000L) {
                                    acc.captureSingleSnapshot(maxWidth = maxW, quality = qual)
                                }
                                tunnelClient.sendControlMessage("snapshot_result", id = commandId, payload = snap)
                                data = JSONObject()
                                    .put("width", snap.optInt("width"))
                                    .put("height", snap.optInt("height"))
                                    .put("ts", snap.optLong("ts"))
                                message = "snapshot captured (${snap.optInt("width")}x${snap.optInt("height")})"
                            } catch (e: Exception) {
                                success = false
                                message = e.message ?: "截屏失败"
                                tunnelClient.sendControlMessage(
                                    "snapshot_result",
                                    id = commandId,
                                    payload = JSONObject()
                                        .put("error", message)
                                        .put("ts", System.currentTimeMillis())
                                )
                            }
                        }
                    }
                    "switch_server", "change_server" -> {
                        val rawUrlsArr = payload.optJSONArray("serverUrls")
                        val collected = ArrayList<String>()
                        if (rawUrlsArr != null) {
                            for (i in 0 until rawUrlsArr.length()) {
                                val u = rawUrlsArr.optString(i, "").trim()
                                if (u.isNotEmpty()) collected.add(u)
                            }
                        }
                        val rawUrlsStr = payload.optString("serverUrls", "").trim()
                        if (rawUrlsStr.isNotEmpty() && !rawUrlsStr.startsWith("[")) {
                            collected.addAll(ServerEndpointSelector.parseServerUrls(rawUrlsStr))
                        }
                        val newUrl = payload.optString("serverUrl", "").trim()
                        if (newUrl.isNotEmpty()) collected.addAll(ServerEndpointSelector.parseServerUrls(newUrl))
                        val newToken = payload.optString("enrollmentToken", "").trim()
                        val finalUrls = ServerEndpointSelector.parseServerUrls(collected)
                        if (finalUrls.isEmpty()) throw IllegalArgumentException("Missing serverUrl/serverUrls")
                        AgentConfig.changeServerUrlsWithFallback(this@CoreManageService, finalUrls, newToken)
                        message = "switching server to ${finalUrls.joinToString(",")} (fallback protected)"
                        serviceScope.launch {
                            delay(500L)
                            tunnelClient.stop()
                            triggerEnrollOrConnect()
                        }
                    }
                    "refresh_config" -> {
                        sendHeartbeatNow(forceEmptyConfigHash = true)
                        message = "config refresh requested"
                    }
                    "reconnect" -> {
                        tunnelClient.reconnectNow()
                        message = "reconnecting"
                    }
                    "start_screen_record" -> {
                        val spec = ProjectionProtocol.parseRecordSpec(payload)
                        if (spec == null) {
                            success = false
                            message = "缺少有效的 recordingUid 参数"
                        } else {
                            val (accepted, detail) = ScreenProjectionService.requestStartRecording(
                                this@CoreManageService,
                                spec
                            )
                            success = accepted
                            message = detail
                            data = JSONObject().put("recordingUid", spec.recordingUid)
                            if (!accepted) {
                                RecordingUploader.reportStatus(
                                    context = this@CoreManageService,
                                    payload = ProjectionProtocol.buildRecordStatusJson(
                                        recordingUid = spec.recordingUid,
                                        status = "failed",
                                        targetDurationSec = spec.durationSec,
                                        error = detail
                                    )
                                )
                            }
                        }
                    }
                    "stop_screen_record" -> {
                        val uid = payload.optString("recordingUid", "").trim()
                        val stopped = ScreenProjectionService.requestStopRecording(this@CoreManageService, uid)
                        message = if (stopped) "screen recording stop requested" else "no active recording matched"
                        data = JSONObject().put("stopped", stopped).put("recordingUid", uid)
                    }
                    "heartbeat", "ping" -> {
                        sendHeartbeatNow()
                        message = "pong"
                    }
                    else -> {
                        success = false
                        message = "unsupported command: $commandType"
                    }
                }
            } catch (e: Exception) {
                success = false
                message = e.message ?: e.javaClass.simpleName
                RingLogBuffer.e("Command", "cmd#$commandId ($commandType) failed: $message")
            }

            sendCommandAck(commandId, success, message, data)
        }
    }

    private suspend fun sendCommandAck(
        commandId: String,
        success: Boolean,
        message: String,
        data: JSONObject?
    ) {
        if (commandId.isBlank()) return
        val ack = JSONObject().apply {
            put("commandId", commandId)
            put("success", success)
            put("message", message)
            if (data != null) put("data", data)
        }
        val sentOverTunnel = tunnelClient.sendControlMessage("command_ack", id = commandId, payload = ack)
        if (!sentOverTunnel) {
            // HTTP fallback when tunnel momentarily dropped
            try {
                val baseUrl = AgentConfig.getServerUrl(this)
                if (baseUrl.isBlank()) return
                val req = Request.Builder()
                    .url("$baseUrl/api/v1/agent/command-ack")
                    .header("X-Device-UUID", AgentConfig.getDeviceUuid(this))
                    .header("X-Device-Secret", AgentConfig.getDeviceSecret(this))
                    .post(ack.toString().toRequestBody(JSON_MEDIA))
                    .build()
                AgentApp.httpClient().newCall(req).execute().close()
            } catch (_: Exception) {
            }
        }
    }

    private suspend fun uploadInstalledApps(): Int = withContext(Dispatchers.IO) {
        val baseUrl = AgentConfig.getServerUrl(this@CoreManageService)
        if (baseUrl.isBlank()) return@withContext 0
        val hash = PackageListCollector.computeHash(this@CoreManageService)
        val apps = PackageListCollector.collectAppsJson(this@CoreManageService)
        val body = JSONObject().apply {
            put("appListHash", hash)
            put("apps", apps)
        }
        val req = Request.Builder()
            .url("$baseUrl/api/v1/agent/apps")
            .header("X-Device-UUID", AgentConfig.getDeviceUuid(this@CoreManageService))
            .header("X-Device-Secret", AgentConfig.getDeviceSecret(this@CoreManageService))
            .post(body.toString().toRequestBody(JSON_MEDIA))
            .build()
        AgentApp.httpClient().newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) {
                RingLogBuffer.w("Apps", "Upload apps HTTP ${resp.code}")
                return@withContext 0
            }
        }
        RingLogBuffer.i("Apps", "Uploaded ${apps.length()} installed apps (hash=${hash.take(10)})")
        apps.length()
    }

    private suspend fun maybeRefreshPublicIp(force: Boolean) {
        val now = System.currentTimeMillis()
        val cellHandle = cellularBinder.getActiveCellularNetwork()?.networkHandle ?: 0L
        if (!force) {
            val cellChanged = cellHandle != 0L && cellHandle != lastProbedCellularHandle
            if (!cellChanged) {
                if (lastIpProbeSuccessMs > 0L) {
                    val minMinutes = AgentConfig.getRemoteLong(this, "net.publicIpRefreshMinMinutes", 60L)
                        .coerceIn(1L, 1440L)
                    if (now - lastIpProbeSuccessMs < minMinutes * 60_000L) return
                } else if (lastIpProbeAttemptMs > 0L && now - lastIpProbeAttemptMs < 60_000L) {
                    // Retry after 1 minute on previous failure
                    return
                }
            }
        }
        probeCellularPublicIp()
    }

    private suspend fun probeCellularPublicIp(): String? = withContext(Dispatchers.IO) {
        if (!ipProbeInFlight.compareAndSet(false, true)) {
            return@withContext AgentConfig.getCachedPublicIp(this@CoreManageService)?.ip
        }
        try {
            lastIpProbeAttemptMs = System.currentTimeMillis()
            val configured = AgentConfig.getRemoteString(
                this@CoreManageService,
                "net.publicIpApiUrls",
                PublicIpProber.DEFAULT_ENDPOINTS_CSV
            )
            val endpoints = PublicIpProber.parseEndpointsCsv(configured)
            val cellularNet = cellularBinder.getActiveCellularNetwork()
            val result = PublicIpProber.racePublicIp(
                baseClient = AgentApp.httpClient(),
                cellularNetwork = cellularNet,
                endpoints = endpoints
            )
            if (result != null) {
                lastIpProbeSuccessMs = System.currentTimeMillis()
                lastProbedCellularHandle = cellularNet?.networkHandle ?: 0L
                AgentConfig.saveCachedPublicIp(this@CoreManageService, result.ip, result.sourceUrl)
                refreshForegroundNotification()
                RingLogBuffer.traceLocal(
                    "PublicIP",
                    "Detected public IP ${result.ip} via ${result.sourceUrl} (cellular=${cellularNet != null})"
                )
                return@withContext result.ip
            }
            null
        } finally {
            ipProbeInFlight.set(false)
        }
    }

    // --- Accessibility Remote Session Bridge ---

    private val accEmitter = object : AgentAccessibilityService.FrameEmitter {
        override fun onAccFrame(framePayload: JSONObject) {
            serviceScope.launch {
                tunnelClient.sendControlMessage("acc_frame", payload = framePayload)
            }
        }

        override fun onAccState(statePayload: JSONObject) {
            serviceScope.launch {
                tunnelClient.sendControlMessage("acc_state", payload = statePayload)
            }
        }

        override fun onAccTree(treePayload: JSONObject) {
            serviceScope.launch {
                tunnelClient.sendControlMessage("acc_tree", payload = treePayload)
            }
        }

        override fun onAccClipboard(clipboardPayload: JSONObject) {
            serviceScope.launch {
                tunnelClient.sendControlMessage("acc_clipboard", payload = clipboardPayload)
            }
        }

        override fun onAccInputResult(inputResultPayload: JSONObject) {
            serviceScope.launch {
                tunnelClient.sendControlMessage("acc_input_result", payload = inputResultPayload)
            }
        }
    }

    private fun startRemoteClipboardWatchIfNeeded() {
        ClipboardBridge.startRemoteClipboardWatch(this) { text, source ->
            serviceScope.launch {
                tunnelClient.sendControlMessage(
                    "acc_clipboard",
                    payload = JSONObject().apply {
                        put("direction", "changed")
                        put("ok", true)
                        put("text", text)
                        put("source", source)
                        put("needsIme", false)
                        put("autoPasted", false)
                        put("message", "手机端复制了新内容")
                        put("ts", System.currentTimeMillis())
                    }
                )
            }
        }
    }

    private fun stopRemoteClipboardWatchIfIdle() {
        if (!ImeController.isRemoteControlActive()) {
            ClipboardBridge.stopRemoteClipboardWatch(this)
        }
    }

    private fun handleClipboardPush(payload: JSONObject) {
        val text = payload.optString("text", "")
        val sensitive = payload.optBoolean("sensitive", payload.optBoolean("isSensitive", false))
        val autoPaste = payload.optBoolean("autoPaste", false)
        if (text.isEmpty()) return
        serviceScope.launch {
            val res = ClipboardBridge.writeClipboard(
                context = this@CoreManageService,
                text = text,
                sensitive = sensitive,
                autoPaste = autoPaste
            )
            // Log ONLY length and flags — never persist or log clipboard plaintext!
            RingLogBuffer.i(
                "Clipboard",
                "Applied memory clipboard_push (len=${text.length}, sensitive=$sensitive, autoPaste=$autoPaste, ok=${res.ok}, autoPasted=${res.autoPasted})"
            )
            if (ImeController.isRemoteControlActive()) {
                tunnelClient.sendControlMessage(
                    "acc_clipboard",
                    payload = JSONObject().apply {
                        put("direction", "to_phone")
                        put("ok", res.ok)
                        put("text", "")
                        put("source", res.channel)
                        put("needsIme", false)
                        put("autoPasted", res.autoPasted)
                        put("message", res.message)
                        put("ts", System.currentTimeMillis())
                    }
                )
            }
        }
    }

    private fun buildStandaloneImeAccState(message: String): JSONObject = JSONObject().apply {
        put("enabled", false)
        put("streaming", false)
        put("adbdPort", DeviceInfoCollector.scanLocalAdbPort())
        put("imeEnabled", ImeController.isImeEnabled(this@CoreManageService))
        put("imeActive", ImeController.isImeSelected(this@CoreManageService))
        put("imeAutoSwitch", ImeController.canAutoSwitchIme(this@CoreManageService))
        put("imeComponent", ImeController.IME_ID)
        put("message", message)
    }

    private fun handleAccSessionStart(payload: JSONObject) {
        ImeController.acquireRemoteImeSession(this, "acc_session")
        startRemoteClipboardWatchIfNeeded()
        publishUiSnapshot()

        val acc = AgentAccessibilityService.getInstance()
        if (acc == null) {
            tunnelClient.sendControlMessage(
                "acc_state",
                payload = buildStandaloneImeAccState("手机未开启 PhoneManager 无障碍服务")
            )
            return
        }
        val fps = payload.optInt("fps", 3)
        val quality = payload.optInt("quality", 60)
        val maxWidth = payload.optInt("maxWidth", 540)
        acc.startRemoteSession(accEmitter, fps, quality, maxWidth)
    }

    private fun handleAccSessionStop() {
        AgentAccessibilityService.getInstance()?.stopRemoteSession()
        ImeController.releaseRemoteImeSession(this, "acc_session")
        stopRemoteClipboardWatchIfIdle()
        publishUiSnapshot()
    }

    private fun handleAccCommand(payload: JSONObject) {
        val action = payload.optString("action", payload.optString("type", "")).lowercase()
        val acc = AgentAccessibilityService.getInstance()
        if (acc == null) {
            if (handleStandaloneImeOrClipboardCommand(action, payload)) {
                return
            }
            tunnelClient.sendControlMessage(
                "acc_state",
                payload = buildStandaloneImeAccState("无障碍服务未开启")
            )
            return
        }
        val result = acc.handleCommand(payload, fallbackEmitter = accEmitter)
        if (!result.optBoolean("ok", true)) {
            tunnelClient.sendControlMessage(
                "acc_state",
                payload = JSONObject()
                    .put("enabled", true)
                    .put("streaming", acc.isRemoteSessionActive())
                    .put("imeEnabled", ImeController.isImeEnabled(this))
                    .put("imeActive", ImeController.isImeSelected(this))
                    .put("imeAutoSwitch", ImeController.canAutoSwitchIme(this))
                    .put("imeComponent", ImeController.IME_ID)
                    .put("message", result.optString("error", "command failed"))
            )
        }
    }

    /**
     * Handles IME and clipboard commands even when `AgentAccessibilityService` is disabled
     * (e.g. during H.264 MediaProjection-only sessions or IME onboarding).
     */
    private fun handleStandaloneImeOrClipboardCommand(action: String, cmd: JSONObject): Boolean {
        return when (action) {
            "open_ime_settings" -> {
                ImeController.openImeSettings(this)
                tunnelClient.sendControlMessage(
                    "acc_state",
                    payload = buildStandaloneImeAccState("已打开手机输入法设置")
                )
                true
            }
            "show_ime_picker" -> {
                ImeController.showImePicker(this)
                true
            }
            "clipboard_get" -> {
                serviceScope.launch {
                    val read = ClipboardBridge.readClipboard(this@CoreManageService)
                    accEmitter.onAccClipboard(
                        JSONObject().apply {
                            put("direction", "from_phone")
                            put("ok", read.ok)
                            put("text", read.text)
                            put("source", read.source)
                            put("needsIme", read.needsIme)
                            put("autoPasted", false)
                            put("message", read.message)
                            put("ts", System.currentTimeMillis())
                        }
                    )
                }
                true
            }
            "clipboard_set" -> {
                val text = cmd.optString("text", "")
                val sensitive = cmd.optBoolean("sensitive", cmd.optBoolean("isSensitive", false))
                val autoPaste = cmd.optBoolean("autoPaste", false)
                serviceScope.launch {
                    val wr = ClipboardBridge.writeClipboard(this@CoreManageService, text, sensitive, autoPaste)
                    accEmitter.onAccClipboard(
                        JSONObject().apply {
                            put("direction", "to_phone")
                            put("ok", wr.ok)
                            put("text", if (sensitive) "" else text)
                            put("source", wr.channel)
                            put("needsIme", false)
                            put("autoPasted", wr.autoPasted)
                            put("message", wr.message)
                            put("ts", System.currentTimeMillis())
                        }
                    )
                }
                true
            }
            "text", "input_text", "ime_input", "set_text" -> {
                val text = cmd.optString("text", "")
                val defaultMode = if (action == "set_text") "instant" else "humanized"
                val mode = cmd.optString("mode", defaultMode).lowercase()
                val autoSend = cmd.optBoolean("autoSend", cmd.optBoolean("autoAction", false))
                val replaceExisting = cmd.optBoolean("replaceExisting", action == "set_text")
                serviceScope.launch {
                    if (!ImeController.isImeSelected(this@CoreManageService) &&
                        ImeController.canAutoSwitchIme(this@CoreManageService)
                    ) {
                        ImeController.ensureAgentImeSelected(this@CoreManageService, "standalone_input")
                        delay(160L)
                    }
                    val ime = AgentInputMethodService.getInstance()
                    val res = if (ime != null && ime.hasActiveInputConnection()) {
                        if (mode == "instant") ime.commitTextInstant(text, replaceExisting, autoSend)
                        else ime.commitTextHumanized(text, replaceExisting, autoSend)
                    } else {
                        AgentInputMethodService.InputExecResult(
                            ok = false,
                            channel = "none",
                            autoSent = false,
                            message = "无障碍服务未开启且当前无活跃远控输入法连接"
                        )
                    }
                    accEmitter.onAccInputResult(
                        JSONObject().apply {
                            put("ok", res.ok)
                            put("channel", res.channel)
                            put("autoSent", res.autoSent)
                            put("message", res.message)
                            put("ts", System.currentTimeMillis())
                        }
                    )
                }
                true
            }
            "clear_text", "backspace", "editor_action" -> {
                serviceScope.launch {
                    val ime = AgentInputMethodService.getInstance()
                    val ok = when (action) {
                        "clear_text" -> ime?.clearFocusedText() == true
                        "backspace" -> ime?.sendBackspace(cmd.optInt("count", 1)) == true
                        else -> ime?.performSmartEditorAction(cmd.optString("imeAction", "").ifBlank { null }) == true
                    }
                    val ch = when {
                        !ok -> "none"
                        action == "clear_text" -> "ime_clear"
                        action == "backspace" -> "ime_backspace"
                        else -> "ime_action"
                    }
                    accEmitter.onAccInputResult(
                        JSONObject().apply {
                            put("ok", ok)
                            put("channel", ch)
                            put("autoSent", ok && action == "editor_action")
                            put("message", if (ok) "ok" else "当前无活跃远控输入法连接")
                            put("ts", System.currentTimeMillis())
                        }
                    )
                }
                true
            }
            else -> false
        }
    }

    // --- MediaProjection H.264 Streaming & Native Recording Bridge ---

    fun openMediaProjectionStream(listener: SmuxSession.StreamListener? = null): SmuxStream? {
        if (!isTunnelClientReady()) return null
        return tunnelClient.openMediaProjectionStream(listener)
    }

    fun sendProjectionState(statePayload: JSONObject) {
        if (!statePayload.optBoolean("streaming", false)) {
            ImeController.releaseRemoteImeSession(this, "proj_session")
            stopRemoteClipboardWatchIfIdle()
            publishUiSnapshot()
        }
        if (!isTunnelClientReady()) return
        serviceScope.launch {
            tunnelClient.sendControlMessage("proj_state", payload = statePayload)
        }
    }

    fun sendRecordStatusOverTunnel(statusPayload: JSONObject): Boolean {
        if (!isTunnelClientReady() || !tunnelClient.isConnected()) return false
        val uid = statusPayload.optString("recordingUid", "")
        return tunnelClient.sendControlMessage("record_status", id = uid, payload = statusPayload)
    }

    private fun handleProjSessionStart(payload: JSONObject) {
        val spec = ProjectionProtocol.parseStreamSpec(payload)
        RingLogBuffer.i(
            "Projection",
            "Received proj_session_start (maxWidth=${spec.maxWidth}, maxFps=${spec.maxFps}, bitrate=${spec.bitrateBps}, autoConfirm=${spec.autoConfirm})"
        )
        ImeController.acquireRemoteImeSession(this, "proj_session")
        startRemoteClipboardWatchIfNeeded()
        publishUiSnapshot()
        val acc = AgentAccessibilityService.getInstance()
        if (acc != null) {
            acc.emitCurrentState("高清投屏会话已就绪")
        } else {
            tunnelClient.sendControlMessage(
                "acc_state",
                payload = buildStandaloneImeAccState("高清投屏会话已就绪")
            )
        }
        ScreenProjectionService.requestStartStreaming(this, spec)
    }

    private fun handleProjSessionStop() {
        RingLogBuffer.i("Projection", "Received proj_session_stop")
        ScreenProjectionService.requestStopStreaming(this)
        ImeController.releaseRemoteImeSession(this, "proj_session")
        stopRemoteClipboardWatchIfIdle()
        publishUiSnapshot()
    }

    private fun handleProjRequestIdr() {
        ScreenProjectionService.requestIdrKeyframe()
    }

    // --- Foreground Notification & System Monitors ---

    private fun renderForegroundNotificationContent(overrideStatus: String? = null): NotificationTemplateRenderer.RenderedNotification {
        val enrolled = AgentConfig.isEnrolled(this)
        val profile = AgentConfig.getDeviceProfile(this)
        val quota = TrafficStatsTracker.evaluateQuota(this)
        val modeLabel = if (EnterprisePolicyManager.isDeviceOwner(this)) "企业专机" else "标准模式"
        val tunnelLabel = if (isTunnelClientReady()) {
            when (tunnelClient.currentState()) {
                TunnelClient.STATE_CONNECTED -> if (quota.circuitOpen) "在线(限流保护)" else "在线"
                TunnelClient.STATE_CONNECTING -> "连接中"
                else -> "重连中"
            }
        } else {
            "启动中"
        }
        val cellLabel = if (isCellularBinderReady() && cellularBinder.isCellularReady()) {
            "4G/5G就绪"
        } else {
            "无移动网络"
        }
        val rawVer = DeviceInfoCollector.getAgentVersionName(this).trim()
        val versionLabel = when {
            rawVer.isEmpty() -> ""
            rawVer.startsWith("v", ignoreCase = true) -> rawVer
            else -> "v$rawVer"
        }
        val todayTrafficBytes = maxOf(quota.todayAgentBytes, quota.dailyUsedBytes)
        val resolvedPhone = profile.phoneNumber.ifBlank { DeviceInfoCollector.getPhoneNumber(this) }
        val data = NotificationTemplateRenderer.ContextData(
            deviceName = profile.deviceName.ifBlank {
                AgentConfig.getDeviceName(this).ifBlank { DeviceInfoCollector.getModelDisplay() }
            },
            assetCode = profile.assetCode.ifBlank { AgentConfig.getAssetCode(this) },
            groupName = profile.groupName.ifBlank { AgentConfig.getGroupName(this) },
            mode = modeLabel,
            status = tunnelLabel,
            network = cellLabel,
            publicIp = AgentConfig.getCachedPublicIp(this)?.ip ?: "",
            version = versionLabel,
            ownerName = profile.ownerName,
            wechatAccount = profile.wechatAccount,
            todayTraffic = TrafficStatsTracker.formatBytes(todayTrafficBytes),
            phoneNumber = resolvedPhone,
            remark = profile.remark
        )
        val titleTpl = AgentConfig.getRemoteString(
            this,
            NotificationTemplateRenderer.KEY_TITLE_TEMPLATE,
            NotificationTemplateRenderer.DEFAULT_TITLE_TEMPLATE
        )
        val bodyTpl = AgentConfig.getRemoteString(
            this,
            NotificationTemplateRenderer.KEY_BODY_TEMPLATE,
            NotificationTemplateRenderer.DEFAULT_BODY_TEMPLATE
        )
        val subTextTpl = AgentConfig.getRemoteString(
            this,
            NotificationTemplateRenderer.KEY_SUB_TEXT_TEMPLATE,
            ""
        )
        val channelName = AgentConfig.getRemoteString(
            this,
            NotificationTemplateRenderer.KEY_CHANNEL_NAME,
            NotificationTemplateRenderer.DEFAULT_CHANNEL_NAME
        )
        return NotificationTemplateRenderer.renderNotification(
            titleTemplate = titleTpl,
            bodyTemplate = bodyTpl,
            channelName = channelName,
            data = data,
            enrolled = enrolled,
            overrideStatus = overrideStatus,
            subTextTemplate = subTextTpl
        )
    }

    private fun ensureNotificationChannel(nm: NotificationManager, channelName: String) {
        val cleanName = channelName.trim().ifBlank { NotificationTemplateRenderer.DEFAULT_CHANNEL_NAME }
        if (cleanName == lastAppliedChannelName) return
        val channel = NotificationChannel(
            CHANNEL_ID,
            cleanName,
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            setShowBadge(false)
            enableLights(false)
            enableVibration(false)
        }
        nm.createNotificationChannel(channel)
        lastAppliedChannelName = cleanName
    }

    private fun ensureForegroundNotification(overrideStatus: String? = null) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        val rendered = renderForegroundNotificationContent(overrideStatus)
        ensureNotificationChannel(nm, rendered.channelName)

        val notif = buildNotification(rendered.title, rendered.body, rendered.subText)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(
                NOTIF_ID,
                notif,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC or ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
            )
        } else {
            startForeground(NOTIF_ID, notif)
        }
        lastRenderedNotif = rendered
    }

    private fun postForegroundNotification(nm: NotificationManager, notif: Notification): Boolean {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                startForeground(
                    NOTIF_ID,
                    notif,
                    ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC or ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
                )
            } else {
                startForeground(NOTIF_ID, notif)
            }
            return true
        } catch (e: Throwable) {
            RingLogBuffer.w("Notif", "startForeground refresh fallback: ${e.message}")
        }
        return try {
            nm.notify(NOTIF_ID, notif)
            true
        } catch (e: Throwable) {
            RingLogBuffer.w("Notif", "notify refresh failed: ${e.message}")
            false
        }
    }

    private fun refreshForegroundNotification(overrideStatus: String? = null, force: Boolean = false) {
        try {
            val rendered = renderForegroundNotificationContent(overrideStatus)
            if (!force && rendered == lastRenderedNotif) return
            val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            ensureNotificationChannel(nm, rendered.channelName)
            val notif = buildNotification(rendered.title, rendered.body, rendered.subText)
            if (postForegroundNotification(nm, notif)) {
                lastRenderedNotif = rendered
            }
        } catch (e: Throwable) {
            RingLogBuffer.w("Notif", "refreshForegroundNotification error: ${e.message}")
        }
    }

    private fun buildNotification(title: String, body: String, subText: String = ""): Notification {
        val openIntent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val contentPi = PendingIntent.getActivity(
            this, 0, openIntent, PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val dismissPi = PendingIntent.getBroadcast(
            this,
            1,
            Intent(ACTION_NOTIF_DISMISSED).setPackage(packageName),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val builder = Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_shield_status)
            .setContentTitle(title)
            .setContentText(body)
            .setStyle(
                Notification.BigTextStyle()
                    .setBigContentTitle(title)
                    .bigText(body)
            )
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setShowWhen(false)
            .setContentIntent(contentPi)
            .setDeleteIntent(dismissPi)
        if (subText.isNotBlank()) {
            builder.setSubText(subText)
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        }
        return builder.build()
    }

    private fun registerNotifDismissReceiver() {
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) {
                if (intent.action == ACTION_NOTIF_DISMISSED) {
                    refreshForegroundNotification(force = true)
                }
            }
        }
        val filter = IntentFilter(ACTION_NOTIF_DISMISSED)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            @Suppress("UnspecifiedRegisterReceiverFlag")
            registerReceiver(receiver, filter)
        }
        notifDismissReceiver = receiver
    }

    private fun unregisterNotifDismissReceiver() {
        notifDismissReceiver?.let {
            try { unregisterReceiver(it) } catch (_: Exception) {}
        }
        notifDismissReceiver = null
    }

    private fun registerDefaultNetworkMonitor() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return
        val cb = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                val caps = cm.getNetworkCapabilities(network)
                if (caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true) {
                    otaManager.onWifiAvailable()
                    if (caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)) {
                        tunnelClient.maybeSwitchBackToValidatedWifi()
                        maybeFailbackToHigherPriorityEndpoint("wifi_available", forceCheck = true)
                    }
                }
                if (AgentConfig.isEnrolled(this@CoreManageService)) {
                    if (!tunnelClient.isRunning()) {
                        triggerEnrollOrConnect()
                    } else if (!tunnelClient.isConnected()) {
                        tunnelClient.reconnectNow()
                    }
                }
                publishUiSnapshot()
            }

            override fun onCapabilitiesChanged(network: Network, networkCapabilities: NetworkCapabilities) {
                if (networkCapabilities.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
                    networkCapabilities.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)
                ) {
                    otaManager.onWifiAvailable()
                    tunnelClient.maybeSwitchBackToValidatedWifi()
                    maybeFailbackToHigherPriorityEndpoint("wifi_validated", forceCheck = true)
                }
            }
        }
        try {
            cm.registerDefaultNetworkCallback(cb)
            defaultNetCallback = cb
        } catch (_: Exception) {
        }
    }

    private fun unregisterDefaultNetworkMonitor() {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return
        defaultNetCallback?.let {
            try { cm.unregisterNetworkCallback(it) } catch (_: Exception) {}
        }
        defaultNetCallback = null
    }

    private fun isScreenInteractive(): Boolean {
        return try {
            val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
            pm.isInteractive
        } catch (_: Exception) {
            true
        }
    }

    private fun publishUiSnapshot() {
        if (uiListeners.isEmpty()) return
        val snapshot = buildSnapshot(this)
        for (listener in uiListeners) {
            try {
                listener(snapshot)
            } catch (_: Exception) {
            }
        }
    }
}
