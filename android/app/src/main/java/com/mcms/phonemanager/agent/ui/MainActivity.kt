package com.mcms.phonemanager.agent.ui

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.app.admin.DevicePolicyManager
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color
import android.graphics.Typeface
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.widget.Button
import android.widget.CheckBox
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import com.mcms.phonemanager.agent.R
import com.mcms.phonemanager.agent.core.AdminViewLockManager
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.CoreManageService
import com.mcms.phonemanager.agent.core.DeviceInfoCollector
import com.mcms.phonemanager.agent.core.HiddenUnlockTapCounter
import com.mcms.phonemanager.agent.core.LockedScreenPolicy
import com.mcms.phonemanager.agent.core.NetworkDiagnostics
import com.mcms.phonemanager.agent.core.NotificationTemplateRenderer
import com.mcms.phonemanager.agent.core.OemKeepAliveHelper
import com.mcms.phonemanager.agent.core.OpsPasswordGuard
import com.mcms.phonemanager.agent.core.OtaUpgradeManager
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.core.ScreenKeepAliveCoordinator
import com.mcms.phonemanager.agent.core.ServerEndpointSelector
import com.mcms.phonemanager.agent.core.TrafficStatsTracker
import com.mcms.phonemanager.agent.enterprise.EnterpriseAdminReceiver
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import com.mcms.phonemanager.agent.ime.ImeController
import com.mcms.phonemanager.agent.tunnel.TunnelClient
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.Locale
import kotlin.math.roundToInt

/**
 * Ultra-clean, zero-bloat single-screen native [Activity] (NO AppCompat, NO Material, NO ConstraintLayout).
 *
 * Lifecycle discipline:
 * - Registers in-process state listener + 3-second lightweight foreground telemetry refresh strictly
 *   in [onStart] and immediately cancels/unregisters them in [onStop].
 * - Never leaks Activity context to any singleton or background service.
 * - Enrollment form automatically collapses & locks once bound to prevent employee tampering.
 * - Long-pressing the version row / footer gates ops diagnostics behind [OpsPasswordGuard] when enabled.
 */
class MainActivity : Activity() {

    private companion object {
        private const val FOREGROUND_REFRESH_INTERVAL_MS = 3_000L
    }

    // Admin Unlocked Banner & Minimal Lock Card views
    private lateinit var bannerAdminUnlocked: LinearLayout
    private lateinit var btnAdminDiag: TextView
    private lateinit var btnAdminLock: TextView
    private lateinit var cardMinimalUnlock: LinearLayout
    private lateinit var tvMinimalVersion: TextView
    private lateinit var btnAdminUnlock: TextView

    // Header Card views
    private lateinit var svMainRoot: ScrollView
    private lateinit var ivBrandMark: ImageView
    private lateinit var tvDeviceTitle: TextView
    private lateinit var tvAssetCodeBadge: TextView
    private lateinit var tvDeviceSubtitle: TextView
    private lateinit var divHeaderStatus: View
    private lateinit var layoutHeaderStatus: LinearLayout
    private lateinit var viewStatusDot: View
    private lateinit var tvOnlineStatus: TextView
    private lateinit var tvTunnelTransport: TextView
    private lateinit var tvModeBadge: TextView
    private lateinit var tvActiveServerInfo: TextView

    // Active OTA Banner Card views (visible in BOTH Minimal Locked & Unlocked Admin Modes)
    private lateinit var cardOtaBanner: LinearLayout
    private lateinit var tvOtaBannerTitle: TextView
    private lateinit var tvOtaBannerBadge: TextView
    private lateinit var tvOtaBannerMessage: TextView
    private lateinit var pbOtaBanner: ProgressBar
    private lateinit var btnOtaBannerAction: Button

    // Server-Controlled Enterprise Notice Card views (Locked Mode only)
    private lateinit var cardLockedNotice: LinearLayout
    private lateinit var tvLockedNoticeTitle: TextView
    private lateinit var tvLockedNoticeBody: TextView

    // Enrollment Card views
    private lateinit var cardEnroll: LinearLayout
    private lateinit var etServerUrl: EditText
    private lateinit var etEnrollToken: EditText
    private lateinit var btnConnect: Button
    private lateinit var btnNetworkDiag: Button
    private lateinit var tvEnrollError: TextView

    // Business Profile Card views
    private lateinit var cardProfile: LinearLayout
    private lateinit var rowProfileOwner: LinearLayout
    private lateinit var tvProfileOwner: TextView
    private lateinit var divProfileWechat: View
    private lateinit var rowProfileWechat: LinearLayout
    private lateinit var tvProfileWechat: TextView
    private lateinit var divProfileGroup: View
    private lateinit var rowProfileGroup: LinearLayout
    private lateinit var tvProfileGroup: TextView
    private lateinit var divProfileProxyPort: View
    private lateinit var rowProfileProxyPort: LinearLayout
    private lateinit var tvProfileProxyPort: TextView
    private lateinit var divProfilePhone: View
    private lateinit var rowProfilePhone: LinearLayout
    private lateinit var tvProfilePhone: TextView
    private lateinit var divProfileRemark: View
    private lateinit var rowProfileRemark: LinearLayout
    private lateinit var tvProfileRemark: TextView
    private lateinit var divProfileCustom: View
    private lateinit var layoutCustomFields: LinearLayout

    // Traffic & Quota Card views
    private lateinit var cardTraffic: LinearLayout
    private lateinit var tvQuotaStatusBadge: TextView
    private lateinit var bannerQuotaCircuit: LinearLayout
    private lateinit var tvQuotaBannerTitle: TextView
    private lateinit var tvQuotaBannerReason: TextView
    private lateinit var tvTrafficTodayValue: TextView
    private lateinit var pbTrafficToday: ProgressBar
    private lateinit var tvTrafficMonthValue: TextView
    private lateinit var pbTrafficMonth: ProgressBar
    private lateinit var tvTrafficBreakdownToday: TextView
    private lateinit var tvTrafficBreakdownMonth: TextView

    // Local Telemetry Card views
    private lateinit var cardTelemetry: LinearLayout
    private lateinit var tvTelModel: TextView
    private lateinit var tvTelAndroid: TextView
    private lateinit var tvTelBattery: TextView
    private lateinit var tvTelTemp: TextView
    private lateinit var tvTelMemory: TextView
    private lateinit var tvTelStorage: TextView
    private lateinit var tvTelCarrier: TextView
    private lateinit var tvTelSignalPhone: TextView
    private lateinit var tilePublicIp: LinearLayout
    private lateinit var tvTelPublicIpCopy: TextView
    private lateinit var tvTelPublicIp: TextView
    private lateinit var tvTelPublicIpMeta: TextView
    private lateinit var tileWifiLan: LinearLayout
    private lateinit var tvTelTunnelTag: TextView
    private lateinit var tvTelWifiLan: TextView
    private lateinit var tileHardwareIds: LinearLayout
    private lateinit var tvTelHardwareIds: TextView

    // Health Check Card views
    private lateinit var cardHealth: LinearLayout
    private lateinit var rowKeepAlive: LinearLayout
    private lateinit var tvKeepAliveDesc: TextView
    private lateinit var tvKeepAliveBadge: TextView
    private lateinit var rowAccessibility: LinearLayout
    private lateinit var tvAccessibilityBadge: TextView
    private lateinit var rowIme: LinearLayout
    private lateinit var tvImeDesc: TextView
    private lateinit var tvImeBadge: TextView
    private lateinit var rowCellular: LinearLayout
    private lateinit var tvCellularBadge: TextView
    private lateinit var rowVersion: LinearLayout
    private lateinit var tvVersionDesc: TextView
    private lateinit var tvVersionBadge: TextView
    private lateinit var tvFooterHint: TextView

    private val activityScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var foregroundRefreshJob: Job? = null
    private var diagJob: Job? = null
    private var opsLockoutJob: Job? = null

    private var activeDiagDialog: AlertDialog? = null
    private var activeOpsDiagDialog: AlertDialog? = null
    private var activeSwitchServerDialog: AlertDialog? = null
    private var activeUnbindDialog: AlertDialog? = null
    private var activeOtaDialog: AlertDialog? = null
    private var activeOpsPasswordDialog: AlertDialog? = null
    private var activeCopyDialog: AlertDialog? = null
    private var onDiagPausedByStop: (() -> Unit)? = null

    private var checkingUpdate: Boolean = false
    private var pendingManualOtaRelease: JSONObject? = null
    private var waitingUnknownSourcesPermission: Boolean = false
    private var waitingUnknownSourcesForCachedApk: Boolean = false
    private var awaitingManualOtaResult: Boolean = false
    private var lastShownOtaErrorSeq: Long = -1L
    private var lastPromptedOtaPermSeq: Long = -1L
    private var pendingOtaNotificationInstall: Boolean = false
    private var lastOtaBannerBarResId: Int = R.drawable.progress_bar_blue

    private var latestSnapshot: CoreManageService.UiSnapshot? = null
    private var lastCustomFieldsRendered: List<AgentConfig.CustomField> = emptyList()
    private var lastTodayBarResId: Int = R.drawable.progress_bar_blue
    private var lastMonthBarResId: Int = R.drawable.progress_bar_blue
    private val hiddenUnlockTapCounter = HiddenUnlockTapCounter()

    private val stateListener: (CoreManageService.UiSnapshot) -> Unit = { snap ->
        runOnUiThread {
            if (!isFinishing && !isDestroyed) {
                renderSnapshot(snap)
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        AgentConfig.applyBootstrapIfNeeded(this)
        configureEdgeToEdgeAndSystemBars()
        setContentView(R.layout.activity_main)

        bindViews()
        applySafeWindowInsets()
        handleEnterpriseProvisioningIntent(intent)
        handleOtaNotificationIntent(intent)
        setupInteractions()
        requestEssentialPermissionsIfNeeded()

        if (AgentConfig.getServerUrls(this).isNotEmpty()) {
            CoreManageService.start(this)
        }
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleEnterpriseProvisioningIntent(intent)
        handleOtaNotificationIntent(intent)
    }

    override fun onStart() {
        super.onStart()
        val autoRelocked = AdminViewLockManager.onActivityStarted()
        if (autoRelocked) {
            dismissAdminDialogs()
            Toast.makeText(this, "管理员视图已自动锁定", Toast.LENGTH_SHORT).show()
        }
        OtaUpgradeManager.attachForegroundActivity(this)
        CoreManageService.addUiListener(stateListener)
        renderSnapshot(CoreManageService.buildSnapshot(this))
        startForegroundRefreshLoop()
    }

    override fun onResume() {
        super.onResume()
        val handledPermissionReturn = maybeResumePendingManualOtaAfterPermission()
        if (!handledPermissionReturn && pendingOtaNotificationInstall) {
            pendingOtaNotificationInstall = false
            triggerCachedOtaInstallWithPermissionCheck()
        }
    }

    override fun onStop() {
        AdminViewLockManager.onActivityStopped()
        hiddenUnlockTapCounter.reset()
        stopForegroundRefreshLoop()
        opsLockoutJob?.cancel()
        opsLockoutJob = null
        val wasRunning = diagJob?.isActive == true
        cancelNetworkDiagnostics()
        if (wasRunning) {
            onDiagPausedByStop?.invoke()
        }
        OtaUpgradeManager.detachForegroundActivity(this)
        CoreManageService.removeUiListener(stateListener)
        super.onStop()
    }

    override fun onDestroy() {
        stopForegroundRefreshLoop()
        opsLockoutJob?.cancel()
        opsLockoutJob = null
        onDiagPausedByStop = null
        dismissAdminDialogs()
        activeOpsPasswordDialog?.dismiss()
        activeOpsPasswordDialog = null
        pendingManualOtaRelease = null
        waitingUnknownSourcesPermission = false
        waitingUnknownSourcesForCachedApk = false
        activityScope.cancel()
        super.onDestroy()
    }

    /** Dismisses every admin/diagnostic/sensitive dialog on manual lock, 3-min auto-relock, or destroy. */
    private fun dismissAdminDialogs() {
        cancelNetworkDiagnostics()
        activeOpsDiagDialog?.dismiss()
        activeOpsDiagDialog = null
        activeSwitchServerDialog?.dismiss()
        activeSwitchServerDialog = null
        activeUnbindDialog?.dismiss()
        activeUnbindDialog = null
        activeDiagDialog?.dismiss()
        activeDiagDialog = null
        activeCopyDialog?.dismiss()
        activeCopyDialog = null
        activeOtaDialog?.dismiss()
        activeOtaDialog = null
    }

    private fun startForegroundRefreshLoop() {
        foregroundRefreshJob?.cancel()
        val appCtx = applicationContext
        foregroundRefreshJob = activityScope.launch {
            while (isActive) {
                delay(FOREGROUND_REFRESH_INTERVAL_MS)
                val snap = try {
                    withContext(Dispatchers.IO) {
                        CoreManageService.buildSnapshot(appCtx)
                    }
                } catch (_: CancellationException) {
                    break
                } catch (_: Exception) {
                    continue
                }
                if (!isFinishing && !isDestroyed) {
                    renderSnapshot(snap)
                }
            }
        }
    }

    private fun stopForegroundRefreshLoop() {
        foregroundRefreshJob?.cancel()
        foregroundRefreshJob = null
    }

    private fun cancelNetworkDiagnostics() {
        diagJob?.cancel()
        diagJob = null
    }

    private fun dp(value: Int): Int = (value * resources.displayMetrics.density).roundToInt()

    private fun readFallbackStatusBarHeightPx(): Int {
        val resId = resources.getIdentifier("status_bar_height", "dimen", "android")
        return if (resId > 0) resources.getDimensionPixelSize(resId) else dp(24)
    }

    @Suppress("DEPRECATION")
    private fun configureEdgeToEdgeAndSystemBars() {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                window.setDecorFitsSystemWindows(false)
                window.attributes = window.attributes.apply {
                    layoutInDisplayCutoutMode =
                        WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS
                }
                if (Build.VERSION.SDK_INT < Build.VERSION_CODES.VANILLA_ICE_CREAM) {
                    window.statusBarColor = Color.TRANSPARENT
                    window.navigationBarColor = Color.TRANSPARENT
                }
                window.insetsController?.setSystemBarsAppearance(
                    WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or
                        WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS,
                    WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS or
                        WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS
                )
            } else {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    window.attributes = window.attributes.apply {
                        layoutInDisplayCutoutMode =
                            WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
                    }
                }
                window.statusBarColor = Color.TRANSPARENT
                window.navigationBarColor = Color.parseColor("#F4F6FA")
                var flags = View.SYSTEM_UI_FLAG_LAYOUT_STABLE or
                    View.SYSTEM_UI_FLAG_LAYOUT_FULLSCREEN or
                    View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
                    flags = flags or View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR
                }
                window.decorView.systemUiVisibility = flags
            }
        } catch (_: Exception) {
        }
    }

    @Suppress("DEPRECATION")
    private fun applySafeWindowInsets() {
        val extraHorizontalPx = dp(18)
        val extraTopPx = dp(16)
        val extraBottomPx = dp(28)
        val fallbackTopPx = readFallbackStatusBarHeightPx()

        svMainRoot.setPadding(
            extraHorizontalPx,
            fallbackTopPx + extraTopPx,
            extraHorizontalPx,
            extraBottomPx
        )

        svMainRoot.setOnApplyWindowInsetsListener { view, insets ->
            val padding = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val sys = insets.getInsets(WindowInsets.Type.systemBars())
                val cutout = insets.getInsets(WindowInsets.Type.displayCutout())
                val ime = insets.getInsets(WindowInsets.Type.ime())
                SafeInsetsCalculator.compute(
                    systemBarTop = sys.top,
                    cutoutTop = cutout.top,
                    systemBarBottom = sys.bottom,
                    imeBottom = ime.bottom,
                    cutoutBottom = cutout.bottom,
                    systemBarLeft = sys.left,
                    cutoutLeft = cutout.left,
                    systemBarRight = sys.right,
                    cutoutRight = cutout.right,
                    fallbackStatusBarTop = fallbackTopPx,
                    extraHorizontalPx = extraHorizontalPx,
                    extraTopPx = extraTopPx,
                    extraBottomPx = extraBottomPx
                )
            } else {
                val cutout = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) {
                    insets.displayCutout
                } else {
                    null
                }
                SafeInsetsCalculator.compute(
                    systemBarTop = insets.systemWindowInsetTop,
                    cutoutTop = cutout?.safeInsetTop ?: 0,
                    systemBarBottom = insets.systemWindowInsetBottom,
                    imeBottom = 0,
                    cutoutBottom = cutout?.safeInsetBottom ?: 0,
                    systemBarLeft = insets.systemWindowInsetLeft,
                    cutoutLeft = cutout?.safeInsetLeft ?: 0,
                    systemBarRight = insets.systemWindowInsetRight,
                    cutoutRight = cutout?.safeInsetRight ?: 0,
                    fallbackStatusBarTop = fallbackTopPx,
                    extraHorizontalPx = extraHorizontalPx,
                    extraTopPx = extraTopPx,
                    extraBottomPx = extraBottomPx
                )
            }
            view.setPadding(padding.left, padding.top, padding.right, padding.bottom)
            insets
        }
        svMainRoot.requestApplyInsets()
    }

    private fun bindViews() {
        svMainRoot = findViewById(R.id.sv_main_root)
        bannerAdminUnlocked = findViewById(R.id.banner_admin_unlocked)
        btnAdminDiag = findViewById(R.id.btn_admin_diag)
        btnAdminLock = findViewById(R.id.btn_admin_lock)
        cardMinimalUnlock = findViewById(R.id.card_minimal_unlock)
        tvMinimalVersion = findViewById(R.id.tv_minimal_version)
        btnAdminUnlock = findViewById(R.id.btn_admin_unlock)

        ivBrandMark = findViewById(R.id.iv_brand_mark)
        tvDeviceTitle = findViewById(R.id.tv_device_title)
        tvAssetCodeBadge = findViewById(R.id.tv_asset_code_badge)
        tvDeviceSubtitle = findViewById(R.id.tv_device_subtitle)
        divHeaderStatus = findViewById(R.id.div_header_status)
        layoutHeaderStatus = findViewById(R.id.layout_header_status)
        viewStatusDot = findViewById(R.id.view_status_dot)
        tvOnlineStatus = findViewById(R.id.tv_online_status)
        tvTunnelTransport = findViewById(R.id.tv_tunnel_transport)
        tvModeBadge = findViewById(R.id.tv_mode_badge)
        tvActiveServerInfo = findViewById(R.id.tv_active_server_info)

        cardOtaBanner = findViewById(R.id.card_ota_banner)
        tvOtaBannerTitle = findViewById(R.id.tv_ota_banner_title)
        tvOtaBannerBadge = findViewById(R.id.tv_ota_banner_badge)
        tvOtaBannerMessage = findViewById(R.id.tv_ota_banner_message)
        pbOtaBanner = findViewById(R.id.pb_ota_banner)
        btnOtaBannerAction = findViewById(R.id.btn_ota_banner_action)

        cardLockedNotice = findViewById(R.id.card_locked_notice)
        tvLockedNoticeTitle = findViewById(R.id.tv_locked_notice_title)
        tvLockedNoticeBody = findViewById(R.id.tv_locked_notice_body)

        cardEnroll = findViewById(R.id.card_enroll)
        etServerUrl = findViewById(R.id.et_server_url)
        etEnrollToken = findViewById(R.id.et_enroll_token)
        btnConnect = findViewById(R.id.btn_connect)
        btnNetworkDiag = findViewById(R.id.btn_network_diag)
        tvEnrollError = findViewById(R.id.tv_enroll_error)

        cardProfile = findViewById(R.id.card_profile)
        rowProfileOwner = findViewById(R.id.row_profile_owner)
        tvProfileOwner = findViewById(R.id.tv_profile_owner)
        divProfileWechat = findViewById(R.id.div_profile_wechat)
        rowProfileWechat = findViewById(R.id.row_profile_wechat)
        tvProfileWechat = findViewById(R.id.tv_profile_wechat)
        divProfileGroup = findViewById(R.id.div_profile_group)
        rowProfileGroup = findViewById(R.id.row_profile_group)
        tvProfileGroup = findViewById(R.id.tv_profile_group)
        divProfileProxyPort = findViewById(R.id.div_profile_proxy_port)
        rowProfileProxyPort = findViewById(R.id.row_profile_proxy_port)
        tvProfileProxyPort = findViewById(R.id.tv_profile_proxy_port)
        divProfilePhone = findViewById(R.id.div_profile_phone)
        rowProfilePhone = findViewById(R.id.row_profile_phone)
        tvProfilePhone = findViewById(R.id.tv_profile_phone)
        divProfileRemark = findViewById(R.id.div_profile_remark)
        rowProfileRemark = findViewById(R.id.row_profile_remark)
        tvProfileRemark = findViewById(R.id.tv_profile_remark)
        divProfileCustom = findViewById(R.id.div_profile_custom)
        layoutCustomFields = findViewById(R.id.layout_custom_fields)

        cardTraffic = findViewById(R.id.card_traffic)
        tvQuotaStatusBadge = findViewById(R.id.tv_quota_status_badge)
        bannerQuotaCircuit = findViewById(R.id.banner_quota_circuit)
        tvQuotaBannerTitle = findViewById(R.id.tv_quota_banner_title)
        tvQuotaBannerReason = findViewById(R.id.tv_quota_banner_reason)
        tvTrafficTodayValue = findViewById(R.id.tv_traffic_today_value)
        pbTrafficToday = findViewById(R.id.pb_traffic_today)
        tvTrafficMonthValue = findViewById(R.id.tv_traffic_month_value)
        pbTrafficMonth = findViewById(R.id.pb_traffic_month)
        tvTrafficBreakdownToday = findViewById(R.id.tv_traffic_breakdown_today)
        tvTrafficBreakdownMonth = findViewById(R.id.tv_traffic_breakdown_month)

        cardTelemetry = findViewById(R.id.card_telemetry)
        tvTelModel = findViewById(R.id.tv_tel_model)
        tvTelAndroid = findViewById(R.id.tv_tel_android)
        tvTelBattery = findViewById(R.id.tv_tel_battery)
        tvTelTemp = findViewById(R.id.tv_tel_temp)
        tvTelMemory = findViewById(R.id.tv_tel_memory)
        tvTelStorage = findViewById(R.id.tv_tel_storage)
        tvTelCarrier = findViewById(R.id.tv_tel_carrier)
        tvTelSignalPhone = findViewById(R.id.tv_tel_signal_phone)
        tilePublicIp = findViewById(R.id.tile_public_ip)
        tvTelPublicIpCopy = findViewById(R.id.tv_tel_public_ip_copy)
        tvTelPublicIp = findViewById(R.id.tv_tel_public_ip)
        tvTelPublicIpMeta = findViewById(R.id.tv_tel_public_ip_meta)
        tileWifiLan = findViewById(R.id.tile_wifi_lan)
        tvTelTunnelTag = findViewById(R.id.tv_tel_tunnel_tag)
        tvTelWifiLan = findViewById(R.id.tv_tel_wifi_lan)
        tileHardwareIds = findViewById(R.id.tile_hardware_ids)
        tvTelHardwareIds = findViewById(R.id.tv_tel_hardware_ids)

        cardHealth = findViewById(R.id.card_health)
        rowKeepAlive = findViewById(R.id.row_keepalive)
        tvKeepAliveDesc = findViewById(R.id.tv_keepalive_desc)
        tvKeepAliveBadge = findViewById(R.id.tv_keepalive_badge)

        rowAccessibility = findViewById(R.id.row_accessibility)
        tvAccessibilityBadge = findViewById(R.id.tv_accessibility_badge)

        rowIme = findViewById(R.id.row_ime)
        tvImeDesc = findViewById(R.id.tv_ime_desc)
        tvImeBadge = findViewById(R.id.tv_ime_badge)

        rowCellular = findViewById(R.id.row_cellular)
        tvCellularBadge = findViewById(R.id.tv_cellular_badge)

        rowVersion = findViewById(R.id.row_version)
        tvVersionDesc = findViewById(R.id.tv_version_desc)
        tvVersionBadge = findViewById(R.id.tv_version_badge)

        tvFooterHint = findViewById(R.id.tv_footer_hint)

        val savedUrls = AgentConfig.getServerUrls(this)
        if (savedUrls.isNotEmpty()) etServerUrl.setText(savedUrls.joinToString("\n"))
        val savedToken = AgentConfig.getEnrollmentToken(this)
        if (savedToken.isNotBlank()) etEnrollToken.setText(savedToken)
    }

    private fun handleEnterpriseProvisioningIntent(intent: Intent?) {
        if (intent?.action == DevicePolicyManager.ACTION_PROVISIONING_SUCCESSFUL) {
            val extras = EnterpriseAdminReceiver.extractAdminExtras(intent)
            EnterpriseAdminReceiver.applyProvisioningExtras(this, extras)
            if (EnterprisePolicyManager.isDeviceOwner(this)) {
                EnterprisePolicyManager.applyPostProvisioningDefaults(this)
            }
            CoreManageService.start(this, triggerEnroll = true)
        }
    }

    private fun handleOtaNotificationIntent(intent: Intent?) {
        if (intent?.action == OtaUpgradeManager.ACTION_OTA_INSTALL_FROM_NOTIFICATION) {
            // Clear action so configuration changes do not re-trigger install
            intent.action = null
            pendingOtaNotificationInstall = true
        }
    }

    private fun setupInteractions() {
        btnAdminUnlock.setOnClickListener {
            requestAdminUnlock()
        }

        // Hidden unlock gestures (remain active even when explicit bottom unlock button is hidden)
        ivBrandMark.setOnClickListener {
            if (!AdminViewLockManager.isUnlocked() && hiddenUnlockTapCounter.onTap()) {
                requestAdminUnlock()
            }
        }
        ivBrandMark.setOnLongClickListener {
            if (!AdminViewLockManager.isUnlocked()) {
                requestAdminUnlock()
                true
            } else {
                false
            }
        }
        tvDeviceTitle.setOnLongClickListener {
            if (!AdminViewLockManager.isUnlocked()) {
                requestAdminUnlock()
                true
            } else {
                false
            }
        }

        tvMinimalVersion.setOnLongClickListener {
            requestAdminUnlock()
            true
        }

        btnAdminDiag.setOnClickListener {
            // Already unlocked in Admin Mode -> open diagnostics directly without re-asking password
            showDiagnosticDialog()
        }

        btnAdminLock.setOnClickListener {
            AdminViewLockManager.lock()
            dismissAdminDialogs()
            renderSnapshot(CoreManageService.buildSnapshot(this))
            Toast.makeText(this, "已锁定为极简模式", Toast.LENGTH_SHORT).show()
        }

        btnOtaBannerAction.setOnClickListener {
            handleOtaBannerPrimaryAction()
        }

        tvActiveServerInfo.setOnClickListener {
            val url = latestSnapshot?.serverUrl.orEmpty()
            if (url.isNotBlank()) {
                copyToClipboard("服务器地址", url)
            }
        }

        tvAssetCodeBadge.setOnClickListener {
            val code = latestSnapshot?.let { it.assetCode.ifBlank { it.profile.assetCode } }.orEmpty()
            copyToClipboard("手机编号", code)
        }

        tvDeviceSubtitle.setOnClickListener {
            if (!AdminViewLockManager.isUnlocked()) return@setOnClickListener
            val uuid = latestSnapshot?.deviceUuid.orEmpty()
            copyToClipboard("设备 UUID", uuid)
        }

        rowProfileWechat.setOnClickListener {
            val wechat = latestSnapshot?.profile?.wechatAccount.orEmpty()
            copyToClipboard("微信号/账号", wechat)
        }

        rowProfileProxyPort.setOnClickListener {
            val port = latestSnapshot?.profile?.proxyPort ?: 0
            if (port > 0) {
                copyToClipboard("专属代理端口", port.toString())
            }
        }

        rowProfilePhone.setOnClickListener {
            val phone = latestSnapshot?.let { it.profile.phoneNumber.ifBlank { it.phoneNumber } }.orEmpty()
            copyToClipboard("手机号码", phone)
        }

        tilePublicIp.setOnClickListener {
            val ip = latestSnapshot?.publicIp.orEmpty()
            if (ip.isNotBlank()) {
                copyToClipboard("4G 公网 IP", ip)
            } else {
                Toast.makeText(this, "当前尚未探测到 4G 公网出口 IP", Toast.LENGTH_SHORT).show()
            }
        }

        tileWifiLan.setOnClickListener {
            val ip = latestSnapshot?.localIp.orEmpty()
            if (ip.isNotBlank()) {
                copyToClipboard("局域网 IP", ip)
            }
        }

        tileHardwareIds.setOnClickListener {
            val snap = latestSnapshot ?: return@setOnClickListener
            showHardwareIdCopyDialog(snap)
        }

        btnConnect.setOnClickListener {
            val rawUrlInput = etServerUrl.text?.toString()?.trim() ?: ""
            val parsedUrls = ServerEndpointSelector.parseServerUrls(rawUrlInput)
            val token = etEnrollToken.text?.toString()?.trim() ?: ""
            if (parsedUrls.isEmpty() || token.isBlank()) {
                showEnrollError("请填写有效的服务器地址和设备注册口令")
                return@setOnClickListener
            }
            tvEnrollError.visibility = View.GONE
            btnConnect.isEnabled = false
            btnConnect.text = "正在连接..."

            AgentConfig.setServerUrls(this, parsedUrls)
            AgentConfig.setEnrollmentToken(this, token)
            CoreManageService.start(this, triggerEnroll = false)

            val svc = CoreManageService.getInstance()
            if (svc != null) {
                svc.enrollWithCredentials(rawUrlInput, token) { ok, msg ->
                    btnConnect.isEnabled = true
                    btnConnect.text = "连接并启动"
                    if (!ok) {
                        showEnrollError(msg)
                    } else {
                        tvEnrollError.visibility = View.GONE
                        Toast.makeText(this, "设备绑定成功", Toast.LENGTH_SHORT).show()
                    }
                    renderSnapshot(CoreManageService.buildSnapshot(this))
                }
            } else {
                CoreManageService.start(this, triggerEnroll = true)
                btnConnect.postDelayed({
                    btnConnect.isEnabled = true
                    btnConnect.text = "连接并启动"
                    renderSnapshot(CoreManageService.buildSnapshot(this))
                }, 1500L)
            }
        }

        btnNetworkDiag.setOnClickListener {
            val rawInput = etServerUrl.text?.toString()?.trim().orEmpty()
            val targetUrl = ServerEndpointSelector.parseServerUrls(rawInput).firstOrNull()
                ?: AgentConfig.getServerUrl(this)
            showNetworkDiagnosticsDialog(targetUrl)
        }

        rowKeepAlive.setOnClickListener {
            if (!OemKeepAliveHelper.isIgnoringBatteryOptimizations(this)) {
                OemKeepAliveHelper.requestBatteryWhitelist(this)
            } else {
                val opened = OemKeepAliveHelper.openOemAutoStart(this)
                if (!opened) {
                    OemKeepAliveHelper.openAppDetails(this)
                }
            }
        }

        rowAccessibility.setOnClickListener {
            OemKeepAliveHelper.openAccessibilitySettings(this)
        }

        rowIme.setOnClickListener {
            val enabled = ImeController.isImeEnabled(this)
            if (!enabled) {
                Toast.makeText(this, "请在列表中启用「PhoneManager 远控输入法」", Toast.LENGTH_LONG).show()
                ImeController.openImeSettings(this)
            } else {
                ImeController.showImePicker(this)
            }
        }

        rowCellular.setOnClickListener {
            val snap = CoreManageService.buildSnapshot(this)
            if (snap.cellularReady) {
                Toast.makeText(this, "4G/5G 代理网卡运行正常", Toast.LENGTH_SHORT).show()
            } else {
                OemKeepAliveHelper.openMobileNetworkSettings(this)
            }
        }

        rowVersion.setOnClickListener {
            val svc = CoreManageService.getInstance()
            if (svc == null || !AgentConfig.isEnrolled(this)) {
                Toast.makeText(this, "请先绑定服务器后再检查更新", Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            val currentSnap = CoreManageService.buildSnapshot(this)
            if (currentSnap.otaPhase == OtaUpgradeManager.STATE_DOWNLOADING) {
                val hint = currentSnap.otaMessage.ifBlank { "正在下载更新 (${currentSnap.otaProgress}%)..." }
                Toast.makeText(this, hint, Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            if (currentSnap.otaHasCachedApk && (
                    currentSnap.otaPhase == OtaUpgradeManager.STATE_FAILED ||
                        currentSnap.otaPhase == OtaUpgradeManager.STATE_DOWNLOADED ||
                        currentSnap.otaPhase == OtaUpgradeManager.STATE_INSTALLING
                    )
            ) {
                showCachedOtaInstallDialog(
                    snap = currentSnap,
                    isFailure = currentSnap.otaPhase == OtaUpgradeManager.STATE_FAILED
                )
                return@setOnClickListener
            }
            if (currentSnap.otaPhase == OtaUpgradeManager.STATE_DOWNLOADED) {
                val hint = currentSnap.otaMessage.ifBlank { "新版本已下载完成，准备安装..." }
                Toast.makeText(this, hint, Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            triggerManualUpdateCheck()
        }

        // Security boundary: while locked, NEVER jump directly into ops diagnostics/unbind/switch-server
        val openOpsDialog = View.OnLongClickListener {
            if (!AdminViewLockManager.isUnlocked()) {
                requestAdminUnlock()
            } else {
                showDiagnosticDialog()
            }
            true
        }
        rowVersion.setOnLongClickListener(openOpsDialog)
        tvFooterHint.setOnLongClickListener(openOpsDialog)
    }

    private fun requestAdminUnlock() {
        if (AdminViewLockManager.isUnlocked()) {
            renderSnapshot(CoreManageService.buildSnapshot(this))
            return
        }
        if (OpsPasswordGuard.isPasswordRequired(this)) {
            showAdminUnlockPasswordDialog(openDiagAfterUnlock = false)
        } else {
            AdminViewLockManager.unlock()
            renderSnapshot(CoreManageService.buildSnapshot(this))
            Toast.makeText(
                this,
                "当前未设置管理员密码，建议前往后台「远程配置」设置密码",
                Toast.LENGTH_LONG
            ).show()
        }
    }

    private fun buildTemplateContext(snap: CoreManageService.UiSnapshot): NotificationTemplateRenderer.ContextData {
        val modeLabel = if (snap.enterpriseMode) "企业专机" else "标准模式"
        val statusLabel = when {
            !snap.enrolled && snap.hasBootstrapConfig -> "自动接入中"
            !snap.enrolled -> "未绑定"
            snap.tunnelState == TunnelClient.STATE_CONNECTED ->
                if (snap.quota.circuitOpen) "在线(限流保护)" else "在线"
            snap.tunnelState == TunnelClient.STATE_CONNECTING || snap.enrolling -> "连接中"
            else -> "重连中"
        }
        val networkLabel = if (snap.cellularReady) "4G/5G就绪" else "无移动网络"
        val rawVer = DeviceInfoCollector.getAgentVersionName(this).trim()
        val versionLabel = when {
            rawVer.isEmpty() -> ""
            rawVer.startsWith("v", ignoreCase = true) -> rawVer
            else -> "v$rawVer"
        }
        val todayTrafficBytes = maxOf(snap.quota.todayAgentBytes, snap.quota.dailyUsedBytes)
        return NotificationTemplateRenderer.ContextData(
            deviceName = snap.deviceName.ifBlank { snap.modelDisplay.ifBlank { "PhoneManager" } },
            assetCode = snap.assetCode.ifBlank { snap.profile.assetCode }.trim(),
            groupName = snap.groupName.ifBlank { snap.profile.groupName }.trim(),
            mode = modeLabel,
            status = statusLabel,
            network = networkLabel,
            publicIp = snap.publicIp.trim(),
            version = versionLabel,
            ownerName = snap.profile.ownerName.trim(),
            wechatAccount = snap.profile.wechatAccount.trim(),
            todayTraffic = TrafficStatsTracker.formatBytes(todayTrafficBytes),
            phoneNumber = snap.profile.phoneNumber.ifBlank { snap.phoneNumber }.trim(),
            remark = snap.profile.remark.trim()
        )
    }

    private fun renderModeBadge(snap: CoreManageService.UiSnapshot) {
        if (snap.enterpriseMode) {
            tvModeBadge.text = "企业专机 (DO)"
            tvModeBadge.setBackgroundResource(R.drawable.pill_enterprise)
            tvModeBadge.setTextColor(Color.parseColor("#1D4ED8"))
        } else {
            tvModeBadge.text = "标准模式"
            tvModeBadge.setBackgroundResource(R.drawable.pill_standard)
            tvModeBadge.setTextColor(Color.parseColor("#475569"))
        }
    }

    private fun renderActiveServerInfo(snap: CoreManageService.UiSnapshot, show: Boolean) {
        if (show && snap.serverUrl.isNotBlank()) {
            val lanLabel = if (snap.activeServerIsLan) "内网直连" else "公网通道"
            val extraCount = if (snap.serverUrls.size > 1) " (共${snap.serverUrls.size}个地址)" else ""
            tvActiveServerInfo.text = "$lanLabel · ${snap.serverUrl}$extraCount"
            tvActiveServerInfo.visibility = View.VISIBLE
        } else {
            tvActiveServerInfo.visibility = View.GONE
        }
    }

    private fun renderOnlineStatusWidgets(snap: CoreManageService.UiSnapshot, unlocked: Boolean) {
        when {
            !snap.enrolled && snap.hasBootstrapConfig -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_amber)
                tvOnlineStatus.text = "自动接入中"
                tvOnlineStatus.setTextColor(Color.parseColor("#B45309"))
                tvTunnelTransport.visibility = View.GONE
            }
            !snap.enrolled -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_amber)
                tvOnlineStatus.text = "未绑定"
                tvOnlineStatus.setTextColor(Color.parseColor("#B45309"))
                tvTunnelTransport.visibility = View.GONE
            }
            snap.tunnelState == TunnelClient.STATE_CONNECTED -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_green)
                val connSuffix = if (unlocked && snap.activeConnections > 0) " (${snap.activeConnections}流)" else ""
                tvOnlineStatus.text = "运行正常$connSuffix"
                tvOnlineStatus.setTextColor(Color.parseColor("#15803D"))
                if (unlocked) renderTransportBadge(snap.tunnelTransport) else tvTunnelTransport.visibility = View.GONE
            }
            snap.tunnelState == TunnelClient.STATE_CONNECTING || snap.enrolling -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_amber)
                tvOnlineStatus.text = "连接中"
                tvOnlineStatus.setTextColor(Color.parseColor("#B45309"))
                if (unlocked) renderTransportBadge(snap.tunnelTransport) else tvTunnelTransport.visibility = View.GONE
            }
            else -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_red)
                tvOnlineStatus.text = "重连中"
                tvOnlineStatus.setTextColor(Color.parseColor("#B91C1C"))
                if (unlocked) renderTransportBadge(snap.tunnelTransport) else tvTunnelTransport.visibility = View.GONE
            }
        }
    }

    private fun renderLockedNoticeCard(
        snap: CoreManageService.UiSnapshot,
        policy: LockedScreenPolicy,
        tplCtx: NotificationTemplateRenderer.ContextData
    ) {
        if (!snap.enrolled || !policy.noticeEnabled) {
            cardLockedNotice.visibility = View.GONE
            return
        }
        val renderedTitle = if (policy.noticeTitle.isNotBlank()) {
            NotificationTemplateRenderer.render(
                template = policy.noticeTitle,
                data = tplCtx,
                fallback = ""
            )
        } else {
            ""
        }
        val renderedBody = NotificationTemplateRenderer.renderMultiline(
            template = policy.noticeBodyTemplate,
            data = tplCtx,
            fallback = ""
        )
        if (renderedTitle.isEmpty() && renderedBody.isEmpty()) {
            cardLockedNotice.visibility = View.GONE
            return
        }

        val (bgRes, titleColorHex, bodyColorHex) = when (LockedScreenPolicy.normalizeTone(policy.noticeTone)) {
            LockedScreenPolicy.TONE_WARN -> Triple(R.drawable.bg_notice_warn, "#92400E", "#78350F")
            LockedScreenPolicy.TONE_DANGER -> Triple(R.drawable.bg_banner_danger, "#B91C1C", "#991B1B")
            LockedScreenPolicy.TONE_NEUTRAL -> Triple(R.drawable.bg_notice_neutral, "#1E293B", "#475569")
            else -> Triple(R.drawable.bg_admin_banner, "#1E3A8A", "#334155")
        }
        cardLockedNotice.setBackgroundResource(bgRes)
        cardLockedNotice.visibility = View.VISIBLE

        if (renderedTitle.isNotEmpty()) {
            tvLockedNoticeTitle.text = renderedTitle
            tvLockedNoticeTitle.setTextColor(Color.parseColor(titleColorHex))
            tvLockedNoticeTitle.visibility = View.VISIBLE
        } else {
            tvLockedNoticeTitle.visibility = View.GONE
        }

        if (renderedBody.isNotEmpty()) {
            tvLockedNoticeBody.text = renderedBody
            tvLockedNoticeBody.setTextColor(Color.parseColor(bodyColorHex))
            val lp = tvLockedNoticeBody.layoutParams as? LinearLayout.LayoutParams
            if (lp != null) {
                val wantTopMargin = if (renderedTitle.isNotEmpty()) dp(5) else 0
                if (lp.topMargin != wantTopMargin) {
                    lp.topMargin = wantTopMargin
                    tvLockedNoticeBody.layoutParams = lp
                }
            }
            tvLockedNoticeBody.visibility = View.VISIBLE
        } else {
            tvLockedNoticeBody.visibility = View.GONE
        }
    }

    private fun renderHealthCard(snap: CoreManageService.UiSnapshot) {
        tvKeepAliveDesc.text = "息屏策略：${keepAliveModeLabel(snap.keepAliveMode)} · 忽略电池优化与自启保护"
        applyPill(tvKeepAliveBadge, snap.batteryWhitelisted, "已就绪", "去开启")
        applyPill(tvAccessibilityBadge, snap.accessibilityEnabled, "已开启", "去开启")
        renderImeHealthRow(snap)
        applyPill(tvCellularBadge, snap.cellularReady, "已就绪", "未就绪")
        renderVersionRow(snap)
    }

    private fun renderSnapshot(snap: CoreManageService.UiSnapshot) {
        latestSnapshot = snap
        val unlocked = AdminViewLockManager.isUnlocked()
        val verName = DeviceInfoCollector.getAgentVersionName(this)
        val resolvedAsset = snap.assetCode.ifBlank { snap.profile.assetCode }.trim()
        val defaultTitle = snap.deviceName.ifBlank { snap.modelDisplay.ifBlank { "PhoneManager" } }

        // 0. Top Admin Banner
        bannerAdminUnlocked.visibility = if (unlocked) View.VISIBLE else View.GONE
        tvMinimalVersion.text = "v$verName"

        if (!unlocked) {
            val policy = snap.lockedPolicy
            val tplCtx = buildTemplateContext(snap)

            // 1. Header Card (server-controlled locked layout)
            tvDeviceTitle.text = if (policy.headerTitleTemplate.isNotBlank()) {
                NotificationTemplateRenderer.render(
                    template = policy.headerTitleTemplate,
                    data = tplCtx,
                    fallback = defaultTitle
                )
            } else {
                defaultTitle
            }

            if (policy.showAssetCode && resolvedAsset.isNotBlank()) {
                tvAssetCodeBadge.text = resolvedAsset
                tvAssetCodeBadge.visibility = View.VISIBLE
            } else {
                tvAssetCodeBadge.visibility = View.GONE
            }

            val renderedSubtitle = if (policy.headerSubtitleTemplate.isNotBlank()) {
                NotificationTemplateRenderer.render(
                    template = policy.headerSubtitleTemplate,
                    data = tplCtx,
                    fallback = ""
                )
            } else {
                ""
            }
            if (renderedSubtitle.isNotEmpty()) {
                tvDeviceSubtitle.text = renderedSubtitle
                tvDeviceSubtitle.visibility = View.VISIBLE
            } else {
                tvDeviceSubtitle.visibility = View.GONE
            }

            val showStatusRow = policy.showOnlineStatus || policy.showModeBadge
            divHeaderStatus.visibility = if (showStatusRow) View.VISIBLE else View.GONE
            layoutHeaderStatus.visibility = if (showStatusRow) View.VISIBLE else View.GONE
            if (policy.showOnlineStatus) {
                viewStatusDot.visibility = View.VISIBLE
                tvOnlineStatus.visibility = View.VISIBLE
                renderOnlineStatusWidgets(snap, unlocked = false)
            } else {
                viewStatusDot.visibility = View.GONE
                tvOnlineStatus.visibility = View.GONE
                tvTunnelTransport.visibility = View.GONE
            }

            if (policy.showModeBadge) {
                tvModeBadge.visibility = View.VISIBLE
                renderModeBadge(snap)
            } else {
                tvModeBadge.visibility = View.GONE
            }

            renderActiveServerInfo(snap, show = policy.showServerInfo)

            // 1.5 Active OTA Banner Card
            if (policy.showOtaBanner) {
                renderOtaBannerCard(snap)
            } else {
                cardOtaBanner.visibility = View.GONE
            }

            // 1.6 Enterprise Notice Card
            renderLockedNoticeCard(snap, policy, tplCtx)

            // Enrollment Card (generic manual APK when unbound)
            val showManualEnroll = !snap.enrolled && !snap.hasBootstrapConfig
            cardEnroll.visibility = if (showManualEnroll) View.VISIBLE else View.GONE

            // 2. Business Profile Card (field-level policy gated)
            renderProfileCard(snap, unlocked = false)

            // 3. Optional Read-Only Cards (Traffic / Telemetry / Health)
            if (snap.enrolled && policy.showTrafficCard) {
                cardTraffic.visibility = View.VISIBLE
                renderTrafficQuotaCard(snap.quota)
            } else {
                cardTraffic.visibility = View.GONE
            }

            if (snap.enrolled && policy.showTelemetryCard) {
                cardTelemetry.visibility = View.VISIBLE
                renderTelemetryCard(snap)
            } else {
                cardTelemetry.visibility = View.GONE
            }

            if (policy.showHealthCard) {
                cardHealth.visibility = View.VISIBLE
                renderHealthCard(snap)
            } else {
                cardHealth.visibility = View.GONE
            }

            // Footer Minimal Unlock Card
            val showFooterVer = policy.showFooterVersion
            val showFooterBtn = policy.showFooterUnlockButton
            tvMinimalVersion.visibility = if (showFooterVer) View.VISIBLE else View.GONE
            btnAdminUnlock.visibility = if (showFooterBtn) View.VISIBLE else View.GONE
            cardMinimalUnlock.gravity = if (!showFooterVer && showFooterBtn) {
                Gravity.CENTER_VERTICAL or Gravity.END
            } else {
                Gravity.CENTER_VERTICAL
            }
            cardMinimalUnlock.visibility = if (showFooterVer || showFooterBtn) View.VISIBLE else View.GONE
            tvFooterHint.visibility = View.GONE
            return
        }

        // --- Unlocked Admin Mode: Full dashboard (100% unchanged) ---
        cardMinimalUnlock.visibility = View.GONE
        cardLockedNotice.visibility = View.GONE

        tvDeviceTitle.text = defaultTitle
        if (resolvedAsset.isNotBlank()) {
            tvAssetCodeBadge.text = resolvedAsset
            tvAssetCodeBadge.visibility = View.VISIBLE
        } else {
            tvAssetCodeBadge.visibility = View.GONE
        }

        tvDeviceSubtitle.text = "UUID: ${snap.deviceUuid}"
        tvDeviceSubtitle.visibility = View.VISIBLE

        divHeaderStatus.visibility = View.VISIBLE
        layoutHeaderStatus.visibility = View.VISIBLE
        viewStatusDot.visibility = View.VISIBLE
        tvOnlineStatus.visibility = View.VISIBLE
        renderOnlineStatusWidgets(snap, unlocked = true)

        tvModeBadge.visibility = View.VISIBLE
        renderModeBadge(snap)
        renderActiveServerInfo(snap, show = true)

        // 1.5 Active OTA Banner Card
        renderOtaBannerCard(snap)

        // Enrollment Card (only if unbound)
        cardEnroll.visibility = if (snap.enrolled) View.GONE else View.VISIBLE
        cardTraffic.visibility = View.VISIBLE
        cardTelemetry.visibility = View.VISIBLE
        cardHealth.visibility = View.VISIBLE
        tvFooterHint.visibility = View.VISIBLE

        // 2. Business Profile Card
        renderProfileCard(snap, unlocked = true)

        // 3. Agent Traffic & Quota Card
        renderTrafficQuotaCard(snap.quota)

        // 4. Local Hardware & Network Telemetry Card
        renderTelemetryCard(snap)

        // 5. Health Check Card & Keep-Alive Mode subtitle
        renderHealthCard(snap)

        // Footer hint reflecting auto-relock & ops password status
        tvFooterHint.text = if (snap.opsPasswordRequired) {
            "PhoneManager v2 · 离开应用超过 3 分钟自动回锁 · 长按版本号进入运维诊断"
        } else {
            "PhoneManager v2 · 离开应用超过 3 分钟自动回锁（未设管理员密码）"
        }
    }

    private fun renderOtaBannerCard(snap: CoreManageService.UiSnapshot) {
        val phase = snap.otaPhase
        val shouldShow = phase == OtaUpgradeManager.STATE_WAITING_WIFI ||
            phase == OtaUpgradeManager.STATE_DOWNLOADING ||
            phase == OtaUpgradeManager.STATE_DOWNLOADED ||
            phase == OtaUpgradeManager.STATE_INSTALLING ||
            phase == OtaUpgradeManager.STATE_FAILED

        if (!shouldShow) {
            cardOtaBanner.visibility = View.GONE
            return
        }

        cardOtaBanner.visibility = View.VISIBLE
        val rawVer = snap.otaTargetVersionName.trim()
        val verSuffix = when {
            rawVer.isEmpty() -> ""
            rawVer.startsWith("v", ignoreCase = true) -> " · $rawVer"
            else -> " · v$rawVer"
        }
        tvOtaBannerTitle.text = "客户端更新$verSuffix"

        when (phase) {
            OtaUpgradeManager.STATE_WAITING_WIFI -> {
                tvOtaBannerBadge.text = "等待 Wi-Fi"
                tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_warn)
                tvOtaBannerBadge.setTextColor(Color.parseColor("#B45309"))
                tvOtaBannerMessage.text = snap.otaMessage.ifBlank { "当前未连接 Wi-Fi，等待 Wi-Fi 自动下载更新" }
                tvOtaBannerMessage.setTextColor(Color.parseColor("#92400E"))
                pbOtaBanner.visibility = View.VISIBLE
                applyOtaBannerBarDrawable(R.drawable.progress_bar_warn)
                pbOtaBanner.progress = snap.otaProgress.coerceIn(5, 100)
                btnOtaBannerAction.isEnabled = true
                btnOtaBannerAction.alpha = 1f
                btnOtaBannerAction.text = "使用流量立即下载"
            }

            OtaUpgradeManager.STATE_DOWNLOADING -> {
                val pct = snap.otaProgress.coerceIn(0, 100)
                tvOtaBannerBadge.text = "下载中"
                tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_action)
                tvOtaBannerBadge.setTextColor(Color.parseColor("#1677FF"))
                tvOtaBannerMessage.text = snap.otaMessage.ifBlank { "正在下载新版本 ($pct%)..." }
                tvOtaBannerMessage.setTextColor(Color.parseColor("#334155"))
                pbOtaBanner.visibility = View.VISIBLE
                applyOtaBannerBarDrawable(R.drawable.progress_bar_blue)
                pbOtaBanner.progress = pct.coerceAtLeast(5)
                btnOtaBannerAction.isEnabled = false
                btnOtaBannerAction.alpha = 0.65f
                btnOtaBannerAction.text = "下载中 $pct%"
            }

            OtaUpgradeManager.STATE_DOWNLOADED -> {
                if (snap.otaNeedsInstallPermission) {
                    tvOtaBannerBadge.text = "待授权"
                    tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_warn)
                    tvOtaBannerBadge.setTextColor(Color.parseColor("#B45309"))
                    tvOtaBannerMessage.text = snap.otaMessage.ifBlank { OtaUpgradeManager.MISSING_INSTALL_PERMISSION_MESSAGE }
                    tvOtaBannerMessage.setTextColor(Color.parseColor("#92400E"))
                    applyOtaBannerBarDrawable(R.drawable.progress_bar_warn)
                    btnOtaBannerAction.text = "授权并立即安装"
                } else {
                    tvOtaBannerBadge.text = "已就绪"
                    tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_ok)
                    tvOtaBannerBadge.setTextColor(Color.parseColor("#15803D"))
                    tvOtaBannerMessage.text = snap.otaMessage.ifBlank { "新版本已下载校验完成，点击立即安装" }
                    tvOtaBannerMessage.setTextColor(Color.parseColor("#334155"))
                    applyOtaBannerBarDrawable(R.drawable.progress_bar_blue)
                    btnOtaBannerAction.text = "立即安装更新"
                }
                pbOtaBanner.visibility = View.VISIBLE
                pbOtaBanner.progress = snap.otaProgress.coerceIn(80, 100)
                btnOtaBannerAction.isEnabled = true
                btnOtaBannerAction.alpha = 1f

                // Prompt permission dialog at most ONCE per update sequence when already in foreground
                if (snap.otaNeedsInstallPermission &&
                    snap.otaUpdateSeq > 0L &&
                    snap.otaUpdateSeq != lastPromptedOtaPermSeq &&
                    !waitingUnknownSourcesForCachedApk &&
                    !isFinishing &&
                    !isDestroyed &&
                    activeOtaDialog?.isShowing != true
                ) {
                    lastPromptedOtaPermSeq = snap.otaUpdateSeq
                    triggerCachedOtaInstallWithPermissionCheck()
                }
            }

            OtaUpgradeManager.STATE_INSTALLING -> {
                tvOtaBannerBadge.text = "安装中"
                tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_action)
                tvOtaBannerBadge.setTextColor(Color.parseColor("#1677FF"))
                tvOtaBannerMessage.text = snap.otaMessage.ifBlank { "正在调起系统安装器，请确认安装" }
                tvOtaBannerMessage.setTextColor(Color.parseColor("#334155"))
                pbOtaBanner.visibility = View.VISIBLE
                applyOtaBannerBarDrawable(R.drawable.progress_bar_blue)
                pbOtaBanner.progress = snap.otaProgress.coerceIn(85, 100)
                btnOtaBannerAction.isEnabled = true
                btnOtaBannerAction.alpha = 1f
                btnOtaBannerAction.text = if (snap.otaNeedsInstallPermission) "授权并立即安装" else "立即安装更新"
            }

            OtaUpgradeManager.STATE_FAILED -> {
                tvOtaBannerBadge.text = "更新失败"
                tvOtaBannerBadge.setBackgroundResource(R.drawable.pill_danger)
                tvOtaBannerBadge.setTextColor(Color.parseColor("#B91C1C"))
                tvOtaBannerMessage.text = snap.otaMessage.ifBlank { "更新失败，请重试" }
                tvOtaBannerMessage.setTextColor(Color.parseColor("#B91C1C"))
                pbOtaBanner.visibility = View.GONE
                btnOtaBannerAction.isEnabled = true
                btnOtaBannerAction.alpha = 1f
                btnOtaBannerAction.text = when {
                    snap.otaHasCachedApk && snap.otaNeedsInstallPermission -> "授权并立即安装"
                    snap.otaHasCachedApk -> "立即安装更新"
                    else -> "重新检查更新"
                }
            }
        }
    }

    private fun applyOtaBannerBarDrawable(resId: Int) {
        if (resId != lastOtaBannerBarResId) {
            lastOtaBannerBarResId = resId
            applyProgressBarDrawable(pbOtaBanner, resId)
        }
    }

    private fun handleOtaBannerPrimaryAction() {
        val snap = CoreManageService.buildSnapshot(this)
        when (snap.otaPhase) {
            OtaUpgradeManager.STATE_WAITING_WIFI -> {
                val svc = CoreManageService.getInstance()
                if (svc != null && svc.allowMeteredOtaDownloadNow()) {
                    Toast.makeText(this, "已允许本次使用移动数据下载更新", Toast.LENGTH_SHORT).show()
                    renderSnapshot(CoreManageService.buildSnapshot(this))
                } else {
                    Toast.makeText(this, "当前没有等待 Wi-Fi 的更新任务", Toast.LENGTH_SHORT).show()
                }
            }
            OtaUpgradeManager.STATE_DOWNLOADING -> Unit
            OtaUpgradeManager.STATE_DOWNLOADED,
            OtaUpgradeManager.STATE_INSTALLING -> {
                triggerCachedOtaInstallWithPermissionCheck()
            }
            OtaUpgradeManager.STATE_FAILED -> {
                if (snap.otaHasCachedApk) {
                    triggerCachedOtaInstallWithPermissionCheck()
                } else {
                    triggerManualUpdateCheck()
                }
            }
        }
    }

    private fun renderTransportBadge(transport: String) {
        val label = transport.trim()
        if (label.isEmpty()) {
            tvTunnelTransport.visibility = View.GONE
            return
        }
        tvTunnelTransport.visibility = View.VISIBLE
        tvTunnelTransport.text = label
        if (label == TunnelClient.TRANSPORT_CELLULAR_FAILOVER) {
            tvTunnelTransport.setBackgroundResource(R.drawable.pill_transport_failover)
            tvTunnelTransport.setTextColor(Color.parseColor("#B45309"))
        } else {
            tvTunnelTransport.setBackgroundResource(R.drawable.pill_transport)
            tvTunnelTransport.setTextColor(Color.parseColor("#1D4ED8"))
        }
    }

    private fun renderProfileCard(snap: CoreManageService.UiSnapshot, unlocked: Boolean) {
        val policy = snap.lockedPolicy
        if (!snap.enrolled || (!unlocked && !policy.showProfileCard)) {
            cardProfile.visibility = View.GONE
            return
        }
        val profile = snap.profile
        val owner = if (unlocked || policy.showProfileOwner) profile.ownerName.trim() else ""
        val wechat = if (unlocked || policy.showProfileWechat) profile.wechatAccount.trim() else ""
        val group = if (unlocked || policy.showProfileGroup) snap.groupName.ifBlank { profile.groupName }.trim() else ""
        val showPort = (unlocked || policy.showProfileProxyPort) && snap.showProxyPort && profile.proxyPort > 0
        val phone = if (unlocked || policy.showProfilePhoneNumber) {
            profile.phoneNumber.ifBlank { snap.phoneNumber }.trim()
        } else {
            ""
        }
        val remark = if (unlocked || policy.showProfileRemark) profile.remark.trim() else ""
        val customFields = if (unlocked || policy.showProfileCustomFields) {
            profile.customFields.filter { it.label.isNotBlank() && it.value.isNotBlank() }
        } else {
            emptyList()
        }

        val hasAny = owner.isNotEmpty() ||
            wechat.isNotEmpty() ||
            group.isNotEmpty() ||
            showPort ||
            phone.isNotEmpty() ||
            remark.isNotEmpty() ||
            customFields.isNotEmpty()

        if (!hasAny) {
            cardProfile.visibility = View.GONE
            return
        }
        cardProfile.visibility = View.VISIBLE

        var hasPrev = false

        if (owner.isNotEmpty()) {
            rowProfileOwner.visibility = View.VISIBLE
            tvProfileOwner.text = owner
            hasPrev = true
        } else {
            rowProfileOwner.visibility = View.GONE
        }

        if (wechat.isNotEmpty()) {
            divProfileWechat.visibility = if (hasPrev) View.VISIBLE else View.GONE
            rowProfileWechat.visibility = View.VISIBLE
            tvProfileWechat.text = wechat
            hasPrev = true
        } else {
            divProfileWechat.visibility = View.GONE
            rowProfileWechat.visibility = View.GONE
        }

        if (group.isNotEmpty()) {
            divProfileGroup.visibility = if (hasPrev) View.VISIBLE else View.GONE
            rowProfileGroup.visibility = View.VISIBLE
            tvProfileGroup.text = group
            hasPrev = true
        } else {
            divProfileGroup.visibility = View.GONE
            rowProfileGroup.visibility = View.GONE
        }

        if (showPort) {
            divProfileProxyPort.visibility = if (hasPrev) View.VISIBLE else View.GONE
            rowProfileProxyPort.visibility = View.VISIBLE
            val stateHint = if (profile.proxyPortEnabled) "启用" else "停用"
            tvProfileProxyPort.text = ":${profile.proxyPort} ($stateHint)"
            hasPrev = true
        } else {
            divProfileProxyPort.visibility = View.GONE
            rowProfileProxyPort.visibility = View.GONE
        }

        if (phone.isNotEmpty()) {
            divProfilePhone.visibility = if (hasPrev) View.VISIBLE else View.GONE
            rowProfilePhone.visibility = View.VISIBLE
            tvProfilePhone.text = phone
            hasPrev = true
        } else {
            divProfilePhone.visibility = View.GONE
            rowProfilePhone.visibility = View.GONE
        }

        if (remark.isNotEmpty()) {
            divProfileRemark.visibility = if (hasPrev) View.VISIBLE else View.GONE
            rowProfileRemark.visibility = View.VISIBLE
            tvProfileRemark.text = remark
            hasPrev = true
        } else {
            divProfileRemark.visibility = View.GONE
            rowProfileRemark.visibility = View.GONE
        }

        if (customFields.isNotEmpty()) {
            divProfileCustom.visibility = if (hasPrev) View.VISIBLE else View.GONE
            layoutCustomFields.visibility = View.VISIBLE
            if (customFields != lastCustomFieldsRendered) {
                lastCustomFieldsRendered = customFields
                rebuildCustomFieldViews(customFields)
            }
        } else {
            divProfileCustom.visibility = View.GONE
            layoutCustomFields.visibility = View.GONE
            if (lastCustomFieldsRendered.isNotEmpty()) {
                lastCustomFieldsRendered = emptyList()
                layoutCustomFields.removeAllViews()
            }
        }
    }

    private fun rebuildCustomFieldViews(fields: List<AgentConfig.CustomField>) {
        layoutCustomFields.removeAllViews()
        fields.forEachIndexed { idx, field ->
            if (idx > 0) {
                val div = View(this).apply {
                    setBackgroundColor(Color.parseColor("#EEF2F6"))
                }
                layoutCustomFields.addView(
                    div,
                    LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 1)
                )
            }
            val row = LinearLayout(this).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                isClickable = true
                isFocusable = true
                setPadding(0, dp(8), 0, dp(8))
                setOnClickListener {
                    copyToClipboard(field.label, field.value)
                }
            }
            val tvLabel = TextView(this).apply {
                text = field.label
                textSize = 13f
                setTextColor(Color.parseColor("#6B7280"))
                maxLines = 1
                ellipsize = TextUtils.TruncateAt.END
            }
            val tvValue = TextView(this).apply {
                text = field.value
                textSize = 13.5f
                setTextColor(Color.parseColor("#1677FF"))
                gravity = Gravity.END
                maxLines = 2
                ellipsize = TextUtils.TruncateAt.END
            }
            row.addView(tvLabel, LinearLayout.LayoutParams(dp(96), LinearLayout.LayoutParams.WRAP_CONTENT))
            row.addView(
                tvValue,
                LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                    marginStart = dp(8)
                }
            )
            layoutCustomFields.addView(
                row,
                LinearLayout.LayoutParams(
                    LinearLayout.LayoutParams.MATCH_PARENT,
                    LinearLayout.LayoutParams.WRAP_CONTENT
                )
            )
        }
    }

    private fun renderTrafficQuotaCard(quota: TrafficStatsTracker.QuotaStatus) {
        val isCircuitOrExceeded = quota.circuitOpen || quota.exceeded
        when {
            isCircuitOrExceeded -> {
                tvQuotaStatusBadge.text = if (quota.circuitOpen) "已达上限·熔断" else "已达上限"
                tvQuotaStatusBadge.setBackgroundResource(R.drawable.pill_danger)
                tvQuotaStatusBadge.setTextColor(Color.parseColor("#B91C1C"))
                bannerQuotaCircuit.visibility = View.VISIBLE
                tvQuotaBannerTitle.text = if (quota.circuitOpen) {
                    "已达流量上限 · 4G 代理已自动暂停保护"
                } else {
                    "流量已达到配额上限"
                }
                val reasonPrefix = if (quota.reason.isNotBlank()) "${quota.reason}。" else ""
                tvQuotaBannerReason.text = "${reasonPrefix}管控心跳保持在线，可由后台提额或临时解除限流。"
            }
            quota.warning -> {
                tvQuotaStatusBadge.text = "流量预警"
                tvQuotaStatusBadge.setBackgroundResource(R.drawable.pill_warn)
                tvQuotaStatusBadge.setTextColor(Color.parseColor("#B45309"))
                bannerQuotaCircuit.visibility = View.GONE
            }
            else -> {
                tvQuotaStatusBadge.text = "流量正常"
                tvQuotaStatusBadge.setBackgroundResource(R.drawable.pill_ok)
                tvQuotaStatusBadge.setTextColor(Color.parseColor("#15803D"))
                bannerQuotaCircuit.visibility = View.GONE
            }
        }

        // Daily usage & progress bar
        if (quota.dailyQuotaMb > 0L) {
            val pct = quota.dailyPercent.coerceIn(0, 100)
            tvTrafficTodayValue.text =
                "${formatBytes(quota.dailyUsedBytes)} / ${formatQuotaMb(quota.dailyQuotaMb)} (${quota.dailyPercent}%)"
            pbTrafficToday.visibility = View.VISIBLE
            val barRes = selectQuotaProgressRes(quota.dailyPercent, quota.circuitOpen && quota.dailyPercent >= 100)
            if (barRes != lastTodayBarResId) {
                lastTodayBarResId = barRes
                applyProgressBarDrawable(pbTrafficToday, barRes)
            }
            pbTrafficToday.progress = pct
        } else {
            val displayToday = maxOf(quota.dailyUsedBytes, quota.todayAgentBytes)
            tvTrafficTodayValue.text = "${formatBytes(displayToday)} (不限)"
            pbTrafficToday.visibility = View.GONE
        }

        // Monthly usage & progress bar
        if (quota.monthlyQuotaMb > 0L) {
            val pct = quota.monthlyPercent.coerceIn(0, 100)
            tvTrafficMonthValue.text =
                "${formatBytes(quota.monthlyUsedBytes)} / ${formatQuotaMb(quota.monthlyQuotaMb)} (${quota.monthlyPercent}%)"
            pbTrafficMonth.visibility = View.VISIBLE
            val barRes = selectQuotaProgressRes(quota.monthlyPercent, quota.circuitOpen && quota.monthlyPercent >= 100)
            if (barRes != lastMonthBarResId) {
                lastMonthBarResId = barRes
                applyProgressBarDrawable(pbTrafficMonth, barRes)
            }
            pbTrafficMonth.progress = pct
        } else {
            val displayMonth = maxOf(quota.monthlyUsedBytes, quota.monthAgentBytes)
            tvTrafficMonthValue.text = "${formatBytes(displayMonth)} (不限)"
            pbTrafficMonth.visibility = View.GONE
        }

        tvTrafficBreakdownToday.text =
            "今日拆分：4G 代理转发 ${formatBytes(quota.todayProxyBytes)} · 管控/OTA ${formatBytes(quota.todayControlOtaBytes)}"
        tvTrafficBreakdownMonth.text =
            "本月拆分：4G 代理转发 ${formatBytes(quota.monthProxyBytes)} · 管控/OTA ${formatBytes(quota.monthControlOtaBytes)}"
    }

    private fun selectQuotaProgressRes(percent: Int, hardRed: Boolean): Int = when {
        hardRed || percent >= 100 -> R.drawable.progress_bar_danger
        percent >= 80 -> R.drawable.progress_bar_warn
        else -> R.drawable.progress_bar_blue
    }

    private fun applyProgressBarDrawable(bar: ProgressBar, resId: Int) {
        val bounds = bar.progressDrawable?.bounds
        val drawable = getDrawable(resId) ?: return
        if (bounds != null && !bounds.isEmpty) {
            drawable.bounds = bounds
        }
        bar.progressDrawable = drawable
        val cur = bar.progress
        bar.progress = 0
        bar.progress = cur
    }

    private fun renderTelemetryCard(snap: CoreManageService.UiSnapshot) {
        // Model & Android Version
        tvTelModel.text = snap.modelDisplay.ifBlank { "${Build.BRAND} ${Build.MODEL}".trim() }
        tvTelAndroid.text = snap.androidVersionDisplay.ifBlank { "Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT})" }

        // Battery & Temperature
        val batText = if (snap.batteryLevel >= 0) {
            if (snap.isCharging) "${snap.batteryLevel}% (充电中)" else "${snap.batteryLevel}%"
        } else {
            "--%"
        }
        tvTelBattery.text = batText
        tvTelBattery.setTextColor(
            when {
                snap.isCharging -> Color.parseColor("#15803D")
                snap.batteryLevel in 0..19 -> Color.parseColor("#DC2626")
                else -> Color.parseColor("#111827")
            }
        )
        tvTelTemp.text = if (snap.batteryTempC > 0.1) {
            String.format(Locale.US, "温度 %.1f°C", snap.batteryTempC)
        } else {
            "温度 --"
        }

        // Memory & Storage
        tvTelMemory.text = if (snap.memoryTotalMb > 0L) {
            "RAM ${formatMbToGb(snap.memoryUsedMb)}/${formatMbToGb(snap.memoryTotalMb)}"
        } else {
            "RAM --"
        }
        tvTelStorage.text = if (snap.storageTotalGb > 0L) {
            String.format(Locale.US, "存储 %.1f/%d GB", snap.storageUsedGb, snap.storageTotalGb)
        } else {
            "存储 --"
        }

        // SIM Carrier, Network Type, Signal & Phone Number
        val carrierPart = snap.carrier.trim()
        val netPart = snap.networkType.trim()
        tvTelCarrier.text = when {
            carrierPart.isNotEmpty() && netPart.isNotEmpty() -> "$carrierPart · $netPart"
            carrierPart.isNotEmpty() -> carrierPart
            netPart.isNotEmpty() -> netPart
            else -> "未检测到 SIM"
        }
        val signalStr = if (snap.signalDbm in -160..-1) "${snap.signalDbm} dBm" else "信号 --"
        val phoneStr = snap.phoneNumber.trim()
        tvTelSignalPhone.text = if (phoneStr.isNotEmpty()) "$signalStr · $phoneStr" else signalStr

        // 4G Public Exit IP & Geo/ISP (Controlled by showPublicIp)
        if (snap.showPublicIp) {
            tilePublicIp.visibility = View.VISIBLE
            val ip = snap.publicIp.trim()
            if (ip.isNotEmpty()) {
                tvTelPublicIp.text = ip
                tvTelPublicIp.setTextColor(Color.parseColor("#111827"))
                tvTelPublicIpCopy.visibility = View.VISIBLE
            } else {
                tvTelPublicIp.text = "等待蜂窝公网探测..."
                tvTelPublicIp.setTextColor(Color.parseColor("#6B7280"))
                tvTelPublicIpCopy.visibility = View.GONE
            }
            val metaParts = listOf(
                snap.profile.publicIpLocation.trim(),
                snap.profile.publicIpIsp.trim()
            ).filter { it.isNotEmpty() }
            if (metaParts.isNotEmpty()) {
                tvTelPublicIpMeta.text = metaParts.joinToString(" · ")
                tvTelPublicIpMeta.visibility = View.VISIBLE
            } else {
                tvTelPublicIpMeta.visibility = View.GONE
            }
        } else {
            tilePublicIp.visibility = View.GONE
        }

        // Wi-Fi & Local LAN IP
        val ssid = snap.wifiSsid.trim().ifBlank { "未连接 Wi-Fi" }
        val lan = snap.localIp.trim().ifBlank { "--" }
        tvTelWifiLan.text = "$ssid · $lan"
        tvTelTunnelTag.text = "隧道: ${snap.tunnelTransport.ifBlank { TunnelClient.TRANSPORT_DEFAULT }}"

        // Hardware IDs: IMEI / SN / UUID (Controlled by showHardwareIds)
        if (snap.showHardwareIds) {
            tileHardwareIds.visibility = View.VISIBLE
            val parts = mutableListOf<String>()
            if (snap.imei.isNotBlank()) parts.add("IMEI: ${snap.imei}")
            if (snap.serialNumber.isNotBlank()) parts.add("SN: ${snap.serialNumber}")
            parts.add("UUID: ${snap.deviceUuid}")
            tvTelHardwareIds.text = parts.joinToString("  ·  ")
        } else {
            tileHardwareIds.visibility = View.GONE
        }
    }

    private fun keepAliveModeLabel(mode: String): String =
        when (ScreenKeepAliveCoordinator.normalizeMode(mode)) {
            ScreenKeepAliveCoordinator.MODE_AGGRESSIVE -> "全天候强力"
            ScreenKeepAliveCoordinator.MODE_STANDARD -> "标准省电"
            else -> "智能息屏防杀"
        }

    private fun copyToClipboard(label: String, value: String) {
        val clean = value.trim()
        if (clean.isEmpty()) return
        val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
        if (cm != null) {
            cm.setPrimaryClip(ClipData.newPlainText(label, clean))
            Toast.makeText(this, "已复制 $label", Toast.LENGTH_SHORT).show()
        } else {
            Toast.makeText(this, "剪贴板服务不可用", Toast.LENGTH_SHORT).show()
        }
    }

    private fun showHardwareIdCopyDialog(snap: CoreManageService.UiSnapshot) {
        val items = mutableListOf<Pair<String, String>>()
        if (snap.imei.isNotBlank()) items.add("IMEI" to snap.imei)
        if (snap.serialNumber.isNotBlank()) items.add("SN 序列号" to snap.serialNumber)
        if (snap.deviceUuid.isNotBlank()) items.add("设备 UUID" to snap.deviceUuid)

        if (items.isEmpty()) return
        if (items.size == 1) {
            copyToClipboard(items[0].first, items[0].second)
            return
        }

        val labels = mutableListOf<String>()
        labels.add("复制全部硬件标识")
        items.forEach { (k, v) -> labels.add("复制 $k ($v)") }

        activeCopyDialog?.dismiss()
        activeCopyDialog = AlertDialog.Builder(this)
            .setTitle("复制硬件标识")
            .setItems(labels.toTypedArray()) { _, which ->
                if (which == 0) {
                    val all = items.joinToString("\n") { "${it.first}: ${it.second}" }
                    copyToClipboard("硬件标识", all)
                } else {
                    val pair = items[which - 1]
                    copyToClipboard(pair.first, pair.second)
                }
            }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun showAdminUnlockPasswordDialog(openDiagAfterUnlock: Boolean = false) {
        opsLockoutJob?.cancel()
        activeOpsPasswordDialog?.dismiss()

        val container = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(22), dp(14), dp(22), dp(6))
        }

        val tvHint = TextView(this).apply {
            text = "请输入管理员密码以展开完整设备详情与运维诊断（离线断网亦可本地校验）。"
            textSize = 12.5f
            setTextColor(Color.parseColor("#4B5563"))
            setPadding(0, 0, 0, dp(10))
        }
        container.addView(tvHint)

        val etPassword = EditText(this).apply {
            hint = "请输入管理员密码"
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            imeOptions = EditorInfo.IME_ACTION_DONE
            isSingleLine = true
            setBackgroundResource(R.drawable.bg_input)
            setPadding(dp(12), dp(10), dp(12), dp(10))
            textSize = 14f
            setTextColor(Color.parseColor("#111827"))
        }
        container.addView(
            etPassword,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                dp(44)
            )
        )

        val cbShowPwd = CheckBox(this).apply {
            text = "显示密码"
            textSize = 12.5f
            setTextColor(Color.parseColor("#4B5563"))
            setOnCheckedChangeListener { _, checked ->
                val sel = etPassword.selectionEnd.coerceAtLeast(0)
                etPassword.inputType = if (checked) {
                    InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD
                } else {
                    InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
                }
                etPassword.setSelection(sel.coerceAtMost(etPassword.text?.length ?: 0))
            }
        }
        container.addView(
            cbShowPwd,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.WRAP_CONTENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply {
                topMargin = dp(6)
            }
        )

        val tvError = TextView(this).apply {
            textSize = 12f
            setTextColor(Color.parseColor("#DC2626"))
            visibility = View.GONE
            setPadding(0, dp(6), 0, 0)
        }
        container.addView(tvError)

        val dialog = AlertDialog.Builder(this)
            .setTitle("管理员解锁")
            .setView(container)
            .setPositiveButton("验证并解锁", null)
            .setNegativeButton("取消", null)
            .create()

        fun startLockoutCountdown() {
            opsLockoutJob?.cancel()
            opsLockoutJob = activityScope.launch {
                while (isActive && dialog.isShowing) {
                    val remain = OpsPasswordGuard.checkLockoutRemainingSec(this@MainActivity)
                    val posBtn = dialog.getButton(AlertDialog.BUTTON_POSITIVE)
                    if (remain > 0L) {
                        posBtn?.isEnabled = false
                        posBtn?.text = "已锁定 (${remain}s)"
                        etPassword.isEnabled = false
                        tvError.text = "连续输错次数过多，请 $remain 秒后再试"
                        tvError.visibility = View.VISIBLE
                        delay(1_000L)
                    } else {
                        posBtn?.isEnabled = true
                        posBtn?.text = "验证并解锁"
                        etPassword.isEnabled = true
                        if (tvError.text?.contains("秒后再试") == true || tvError.text?.contains("已锁定") == true) {
                            tvError.visibility = View.GONE
                        }
                        break
                    }
                }
            }
        }

        fun submitPassword() {
            val lockedSec = OpsPasswordGuard.checkLockoutRemainingSec(this)
            if (lockedSec > 0L) {
                startLockoutCountdown()
                return
            }
            val pwd = etPassword.text?.toString().orEmpty()
            if (pwd.isEmpty()) {
                tvError.text = "请输入管理员密码"
                tvError.visibility = View.VISIBLE
                return
            }
            val res = OpsPasswordGuard.verify(this, pwd)
            if (res.ok) {
                opsLockoutJob?.cancel()
                dialog.dismiss()
                AdminViewLockManager.unlock()
                renderSnapshot(CoreManageService.buildSnapshot(this))
                if (openDiagAfterUnlock) {
                    showDiagnosticDialog()
                } else {
                    Toast.makeText(this, "管理员模式已解锁（离开 3 分钟自动回锁）", Toast.LENGTH_SHORT).show()
                }
            } else {
                tvError.text = res.message.ifBlank { "管理员密码错误" }
                tvError.visibility = View.VISIBLE
                etPassword.selectAll()
                if (res.lockedRemainingSec > 0L) {
                    startLockoutCountdown()
                }
            }
        }

        etPassword.setOnEditorActionListener { _, actionId, _ ->
            if (actionId == EditorInfo.IME_ACTION_DONE) {
                submitPassword()
                true
            } else {
                false
            }
        }

        dialog.setOnDismissListener {
            opsLockoutJob?.cancel()
            opsLockoutJob = null
            if (activeOpsPasswordDialog === dialog) {
                activeOpsPasswordDialog = null
            }
        }

        activeOpsPasswordDialog = dialog
        dialog.show()

        dialog.getButton(AlertDialog.BUTTON_POSITIVE)?.setOnClickListener {
            submitPassword()
        }

        if (OpsPasswordGuard.checkLockoutRemainingSec(this) > 0L) {
            startLockoutCountdown()
        }
    }

    private fun renderVersionRow(snap: CoreManageService.UiSnapshot) {
        val verName = DeviceInfoCollector.getAgentVersionName(this)
        val verCode = DeviceInfoCollector.getAgentVersionCode(this)
        val baseLine = "当前版本 v$verName ($verCode)"

        when (snap.otaPhase) {
            OtaUpgradeManager.STATE_WAITING_WIFI -> {
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "等待连接 Wi-Fi 后下载更新..." }}"
                tvVersionDesc.setTextColor(Color.parseColor("#B45309"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = "等待WiFi"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_warn)
                    tvVersionBadge.setTextColor(Color.parseColor("#B45309"))
                }
            }
            OtaUpgradeManager.STATE_DOWNLOADING -> {
                val pctLabel = if (snap.otaProgress > 0) "${snap.otaProgress}%" else "下载中"
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "正在下载更新 $pctLabel..." }}"
                tvVersionDesc.setTextColor(Color.parseColor("#1677FF"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = pctLabel
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                    tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                }
            }
            OtaUpgradeManager.STATE_DOWNLOADED -> {
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "新版本已下载校验完成，点击立即安装" }}"
                tvVersionDesc.setTextColor(Color.parseColor("#1677FF"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = if (snap.otaHasCachedApk) "立即安装" else "准备安装"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                    tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                }
            }
            OtaUpgradeManager.STATE_INSTALLING -> {
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "正在校验并调起安装..." }}"
                tvVersionDesc.setTextColor(Color.parseColor("#1677FF"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = "安装中"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                    tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                }
            }
            OtaUpgradeManager.STATE_INSTALLED -> {
                awaitingManualOtaResult = false
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "更新安装成功" }}"
                tvVersionDesc.setTextColor(Color.parseColor("#15803D"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = "检查更新"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                    tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                }
            }
            OtaUpgradeManager.STATE_FAILED -> {
                val errMsg = snap.otaMessage.ifBlank { "更新失败，请查看运维日志" }
                tvVersionDesc.text = "$baseLine\n升级失败: $errMsg"
                tvVersionDesc.setTextColor(Color.parseColor("#DC2626"))
                if (!checkingUpdate) {
                    if (snap.otaHasCachedApk) {
                        tvVersionBadge.text = "立即安装"
                        tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                        tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                    } else {
                        tvVersionBadge.text = "重新检查"
                        tvVersionBadge.setBackgroundResource(R.drawable.pill_warn)
                        tvVersionBadge.setTextColor(Color.parseColor("#B45309"))
                    }
                }
                if (awaitingManualOtaResult && snap.otaUpdateSeq != lastShownOtaErrorSeq && !isFinishing && !isDestroyed) {
                    awaitingManualOtaResult = false
                    lastShownOtaErrorSeq = snap.otaUpdateSeq
                    if (snap.otaHasCachedApk) {
                        showCachedOtaInstallDialog(snap, isFailure = true)
                    } else {
                        activeOtaDialog?.dismiss()
                        activeOtaDialog = AlertDialog.Builder(this)
                            .setTitle("客户端更新失败")
                            .setMessage(errMsg)
                            .setPositiveButton("我知道了", null)
                            .setNeutralButton("前往开启安装权限") { _, _ ->
                                openUnknownAppSourcesSettings()
                            }
                            .setNegativeButton("重新检查") { _, _ ->
                                triggerManualUpdateCheck()
                            }
                            .show()
                    }
                }
            }
            else -> {
                tvVersionDesc.text = baseLine
                tvVersionDesc.setTextColor(Color.parseColor("#6B7280"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = "检查更新"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_action)
                    tvVersionBadge.setTextColor(Color.parseColor("#1677FF"))
                }
            }
        }
    }

    private fun triggerManualUpdateCheck() {
        val svc = CoreManageService.getInstance()
        if (svc == null || !AgentConfig.isEnrolled(this)) {
            Toast.makeText(this, "请先绑定服务器后再检查更新", Toast.LENGTH_SHORT).show()
            return
        }
        if (checkingUpdate) return

        checkingUpdate = true
        tvVersionBadge.text = "检查中..."
        svc.checkForUpdateManually { hasUpdate, msg, release ->
            checkingUpdate = false
            if (isFinishing || isDestroyed) return@checkForUpdateManually
            renderSnapshot(CoreManageService.buildSnapshot(this))
            if (hasUpdate && release != null) {
                val notes = release.optString("releaseNotes", "").ifBlank { "包含性能优化与稳定性修复" }
                activeOtaDialog?.dismiss()
                activeOtaDialog = AlertDialog.Builder(this)
                    .setTitle(msg)
                    .setMessage(notes)
                    .setPositiveButton("立即更新") { _, _ ->
                        proceedManualOtaWithPermissionCheck(release)
                    }
                    .setNegativeButton("暂不更新", null)
                    .show()
            } else {
                Toast.makeText(this, msg, Toast.LENGTH_SHORT).show()
            }
        }
    }

    private fun showCachedOtaInstallDialog(snap: CoreManageService.UiSnapshot, isFailure: Boolean) {
        val title = if (isFailure) "客户端更新失败" else "新版本安装包已就绪"
        val detail = snap.otaMessage.ifBlank {
            if (isFailure) "上次安装未能完成" else "新版本已下载并完成完整性校验"
        }
        val body = "$detail\n\n本地已保留校验通过的安装包，可直接调起系统安装器（无需重新下载）。" +
            "如系统提示拦截，请先前往开启「安装未知应用 → 始终允许」。"

        activeOtaDialog?.dismiss()
        activeOtaDialog = AlertDialog.Builder(this)
            .setTitle(title)
            .setMessage(body)
            .setPositiveButton("立即调起安装（免重下）") { _, _ ->
                triggerCachedOtaInstallWithPermissionCheck()
            }
            .setNeutralButton("前往开启安装权限") { _, _ ->
                waitingUnknownSourcesForCachedApk = true
                openUnknownAppSourcesSettings()
            }
            .setNegativeButton("重新检查") { _, _ ->
                triggerManualUpdateCheck()
            }
            .show()
    }

    private fun triggerCachedOtaInstallWithPermissionCheck() {
        val isDo = EnterprisePolicyManager.isDeviceOwner(this)
        val canInstall = try {
            packageManager.canRequestPackageInstalls()
        } catch (_: Exception) {
            true
        }
        if (!isDo && !canInstall) {
            activeOtaDialog?.dismiss()
            activeOtaDialog = AlertDialog.Builder(this)
                .setTitle("需要「安装未知应用」权限")
                .setMessage(
                    "Android 系统要求先允许 PhoneManager 安装未知来源应用，才能完成更新。\n\n" +
                        "请点击「前往开启安装权限」打开「允许来自此来源的应用」，返回本页后将免重下自动调起安装。"
                )
                .setPositiveButton("前往开启安装权限") { _, _ ->
                    waitingUnknownSourcesForCachedApk = true
                    openUnknownAppSourcesSettings()
                }
                .setNegativeButton("取消", null)
                .show()
            return
        }
        launchCachedOtaInstallNow()
    }

    private fun launchCachedOtaInstallNow() {
        val svc = CoreManageService.getInstance()
        if (svc == null) {
            Toast.makeText(this, "后台托管服务未就绪，请稍后重试", Toast.LENGTH_SHORT).show()
            return
        }
        if (svc.retryCachedOtaInstall()) {
            awaitingManualOtaResult = true
            Toast.makeText(this, "正在调起本地安装包（免重下）...", Toast.LENGTH_SHORT).show()
            renderSnapshot(CoreManageService.buildSnapshot(this))
        } else {
            Toast.makeText(this, "本地安装包缓存已失效，请重新检查更新", Toast.LENGTH_LONG).show()
            renderSnapshot(CoreManageService.buildSnapshot(this))
        }
    }

    private fun openUnknownAppSourcesSettings() {
        try {
            val intent = Intent(
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:$packageName")
            )
            startActivity(intent)
        } catch (_: Exception) {
            OemKeepAliveHelper.openAppDetails(this)
        }
    }

    private fun proceedManualOtaWithPermissionCheck(release: JSONObject) {
        val isDo = EnterprisePolicyManager.isDeviceOwner(this)
        val canInstall = try {
            packageManager.canRequestPackageInstalls()
        } catch (_: Exception) {
            true
        }
        if (!isDo && !canInstall) {
            pendingManualOtaRelease = release
            activeOtaDialog?.dismiss()
            activeOtaDialog = AlertDialog.Builder(this)
                .setTitle("需要「安装未知应用」权限")
                .setMessage(
                    "Android 系统要求先允许 PhoneManager 安装未知来源应用，才能完成客户端自升级。\n\n" +
                        "请点击「前往授权」开启「允许来自此来源的应用」，授权后返回本页将自动继续下载并安装。"
                )
                .setPositiveButton("前往授权") { _, _ ->
                    waitingUnknownSourcesPermission = true
                    openUnknownAppSourcesSettings()
                }
                .setNegativeButton("取消") { _, _ ->
                    pendingManualOtaRelease = null
                    waitingUnknownSourcesPermission = false
                }
                .setOnCancelListener {
                    if (!waitingUnknownSourcesPermission) {
                        pendingManualOtaRelease = null
                    }
                }
                .show()
            return
        }
        launchManualOta(release)
    }

    private fun maybeResumePendingManualOtaAfterPermission(): Boolean {
        if (waitingUnknownSourcesForCachedApk) {
            waitingUnknownSourcesForCachedApk = false
            val granted = EnterprisePolicyManager.isDeviceOwner(this) || try {
                packageManager.canRequestPackageInstalls()
            } catch (_: Exception) {
                false
            }
            if (granted) {
                launchCachedOtaInstallNow()
            } else {
                Toast.makeText(this, "尚未开启「允许安装未知应用」权限", Toast.LENGTH_LONG).show()
            }
            return true
        }
        if (!waitingUnknownSourcesPermission) return false
        val release = pendingManualOtaRelease ?: run {
            waitingUnknownSourcesPermission = false
            return false
        }
        waitingUnknownSourcesPermission = false
        val granted = EnterprisePolicyManager.isDeviceOwner(this) || try {
            packageManager.canRequestPackageInstalls()
        } catch (_: Exception) {
            false
        }
        pendingManualOtaRelease = null
        if (granted) {
            Toast.makeText(this, "已获得安装权限，正在自动继续更新...", Toast.LENGTH_SHORT).show()
            launchManualOta(release)
        } else {
            Toast.makeText(this, "未开启「允许安装未知应用」权限，已取消本次更新", Toast.LENGTH_LONG).show()
        }
        return true
    }

    private fun launchManualOta(release: JSONObject) {
        val svc = CoreManageService.getInstance()
        if (svc == null) {
            Toast.makeText(this, "后台托管服务未就绪，请稍后重试", Toast.LENGTH_SHORT).show()
            return
        }
        awaitingManualOtaResult = true
        svc.startManualOtaInstall(release)
        Toast.makeText(this, "已开始下载更新，请留意进度提示", Toast.LENGTH_SHORT).show()
        renderSnapshot(CoreManageService.buildSnapshot(this))
    }

    private fun applyPill(view: TextView, ready: Boolean, okText: String, warnText: String) {
        if (ready) {
            view.text = okText
            view.setBackgroundResource(R.drawable.pill_ok)
            view.setTextColor(Color.parseColor("#15803D"))
        } else {
            view.text = warnText
            view.setBackgroundResource(R.drawable.pill_warn)
            view.setTextColor(Color.parseColor("#B45309"))
        }
    }

    private fun renderImeHealthRow(snap: CoreManageService.UiSnapshot) {
        when {
            snap.imeAutoSwitch && snap.imeEnabled -> {
                tvImeDesc.text = "已获自动切换授权 · 远控自动启用、断开恢复原键盘"
                tvImeBadge.text = if (snap.imeActive) "已激活" else "自动切换就绪"
                tvImeBadge.setBackgroundResource(R.drawable.pill_ok)
                tvImeBadge.setTextColor(Color.parseColor("#15803D"))
            }
            snap.imeActive -> {
                tvImeDesc.text = "当前默认输入法 · 远控零遮挡防风控上屏已就绪"
                tvImeBadge.text = "已激活"
                tvImeBadge.setBackgroundResource(R.drawable.pill_ok)
                tvImeBadge.setTextColor(Color.parseColor("#15803D"))
            }
            snap.imeEnabled -> {
                tvImeDesc.text = "已启用 · 点击切换输入法，或连 WebADB 自动授权切换"
                tvImeBadge.text = "点击切换"
                tvImeBadge.setBackgroundResource(R.drawable.pill_action)
                tvImeBadge.setTextColor(Color.parseColor("#1677FF"))
            }
            else -> {
                tvImeDesc.text = "点击启用防风控输入法（中文拟人上屏与快速剪贴板）"
                tvImeBadge.text = "点击启用"
                tvImeBadge.setBackgroundResource(R.drawable.pill_warn)
                tvImeBadge.setTextColor(Color.parseColor("#B45309"))
            }
        }
    }

    private fun showEnrollError(msg: String) {
        tvEnrollError.text = msg
        tvEnrollError.visibility = View.VISIBLE
    }

    private fun showDiagnosticDialog() {
        activeOpsDiagDialog?.dismiss()
        val snap = CoreManageService.buildSnapshot(this)
        val logs = RingLogBuffer.snapshot(30)
        val sb = StringBuilder()
        sb.append("当前服务器: ").append(snap.serverUrl.ifBlank { "(未配置)" })
        if (snap.serverUrl.isNotBlank()) {
            sb.append(if (snap.activeServerIsLan) " [内网直连]" else " [公网通道]")
        }
        sb.append('\n')
        if (snap.serverUrls.isNotEmpty()) {
            val policyLabel = if (AgentConfig.isPreferLan(this)) "内网优先" else "按配置顺序"
            sb.append("候选地址列表 (${snap.serverUrls.size} · $policyLabel):\n")
            snap.serverUrls.forEachIndexed { idx, u ->
                val netTag = if (ServerEndpointSelector.isLanOrPrivateUrl(u)) "内网" else "公网"
                val curMark = if (u.equals(snap.serverUrl, ignoreCase = true)) " ◀ 当前" else ""
                sb.append("  ").append(idx + 1).append(". [").append(netTag).append("] ").append(u).append(curMark).append('\n')
            }
        }
        if (snap.hasBootstrapConfig) {
            sb.append("预配置引导: 已内置 (pm_bootstrap.json)\n")
        }
        if (snap.backupServerUrl.isNotBlank()) {
            sb.append("备用原服务器: ").append(snap.backupServerUrl)
            if (snap.canFallbackServer) sb.append(" [可回退/5次失败自动回退]")
            sb.append('\n')
        }
        sb.append("UUID: ").append(snap.deviceUuid).append('\n')
        if (snap.groupName.isNotBlank()) {
            sb.append("分组: ").append(snap.groupName).append('\n')
        }
        sb.append("状态: ").append(snap.tunnelState)
            .append(" | 通道: ").append(snap.tunnelTransport)
        if (snap.statusDetail.isNotBlank()) sb.append(" · ").append(snap.statusDetail)
        sb.append("\n保活策略: ").append(keepAliveModeLabel(snap.keepAliveMode))
            .append(" | 运维锁: ").append(if (snap.opsPasswordRequired) "已开启" else "免密")
        sb.append("\n今日/本月流量: ").append(formatBytes(maxOf(snap.quota.dailyUsedBytes, snap.quota.todayAgentBytes)))
            .append(" / ").append(formatBytes(maxOf(snap.quota.monthlyUsedBytes, snap.quota.monthAgentBytes)))
        if (snap.quota.circuitOpen) {
            sb.append(" [已熔断保护]")
        }
        if (snap.otaPhase.isNotBlank()) {
            sb.append("\nOTA: ").append(snap.otaPhase)
            if (snap.otaMessage.isNotBlank()) sb.append(" · ").append(snap.otaMessage)
        }
        sb.append("\n4G网卡: ").append(if (snap.cellularReady) "就绪" else "未就绪")
            .append(" | 企业模式: ").append(if (snap.enterpriseMode) "是" else "否")
            .append("\n系统: ").append(snap.androidVersionDisplay.ifBlank { snap.osName })
        if (snap.osBuild.isNotBlank()) {
            sb.append(" [").append(snap.osBuild).append("]")
        }
        sb.append("\n远控输入法: ")
            .append(
                when {
                    snap.imeActive -> "已激活"
                    snap.imeAutoSwitch -> "自动切换就绪"
                    snap.imeEnabled -> "已启用(未选中)"
                    else -> "未启用"
                }
            )
            .append(" (enabled=").append(snap.imeEnabled)
            .append(", autoSwitch=").append(snap.imeAutoSwitch).append(")")
            .append("\n\n--- 最近诊断日志 (${logs.size}) ---\n")
        for (entry in logs) {
            sb.append(entry.formatLine()).append('\n')
        }

        val container = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(20), dp(14), dp(20), dp(8))
        }

        val actionBar = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            setPadding(0, 0, 0, dp(10))
        }

        var parentDialog: AlertDialog? = null

        val btnSwitchServer = Button(this).apply {
            text = "切换服务器"
            textSize = 12f
            isAllCaps = false
            minWidth = 0
            minimumWidth = 0
            setPadding(dp(8), dp(6), dp(8), dp(6))
            setOnClickListener {
                parentDialog?.dismiss()
                showSwitchServerWithFallbackDialog()
            }
        }
        actionBar.addView(
            btnSwitchServer,
            LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
        )

        val btnOpsNetworkDiag = Button(this).apply {
            text = "网络诊断"
            textSize = 12f
            isAllCaps = false
            minWidth = 0
            minimumWidth = 0
            setPadding(dp(8), dp(6), dp(8), dp(6))
            setOnClickListener {
                parentDialog?.dismiss()
                val targetUrl = snap.serverUrl.ifBlank { AgentConfig.getServerUrl(this@MainActivity) }
                showNetworkDiagnosticsDialog(targetUrl)
            }
        }
        actionBar.addView(
            btnOpsNetworkDiag,
            LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = dp(6)
            }
        )

        if (snap.canFallbackServer) {
            val btnFallbackNow = Button(this).apply {
                text = "回退原服务器"
                textSize = 12f
                isAllCaps = false
                minWidth = 0
                minimumWidth = 0
                setPadding(dp(8), dp(6), dp(8), dp(6))
                setOnClickListener {
                    if (AgentConfig.fallbackToLastConnectedServer(this@MainActivity)) {
                        CoreManageService.requestReconnect(this@MainActivity)
                        Toast.makeText(this@MainActivity, "已回退至原服务器", Toast.LENGTH_SHORT).show()
                        parentDialog?.dismiss()
                        renderSnapshot(CoreManageService.buildSnapshot(this@MainActivity))
                    }
                }
            }
            val lp = LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                marginStart = dp(6)
            }
            actionBar.addView(btnFallbackNow, lp)
        }
        container.addView(actionBar)

        val tv = TextView(this).apply {
            text = sb.toString()
            textSize = 11.5f
            setTextColor(Color.parseColor("#1F2937"))
            setTextIsSelectable(true)
        }
        val scroll = ScrollView(this).apply { addView(tv) }
        container.addView(scroll)

        val builder = AlertDialog.Builder(this)
            .setTitle("运维诊断")
            .setView(container)
            .setPositiveButton("关闭", null)
            .setNeutralButton("立即重连") { _, _ ->
                CoreManageService.requestReconnect(this)
                Toast.makeText(this, "已触发隧道重连", Toast.LENGTH_SHORT).show()
            }

        if (snap.enrolled) {
            builder.setNegativeButton("解除绑定") { _, _ ->
                activeUnbindDialog?.dismiss()
                val confirmDlg = AlertDialog.Builder(this)
                    .setTitle("确认解除绑定？")
                    .setMessage("解绑后将清除服务器密钥（含备用回退槽）并断开连接，需重新输入注册口令。")
                    .setPositiveButton("确认解绑") { _, _ ->
                        CoreManageService.requestUnbind(this)
                        renderSnapshot(CoreManageService.buildSnapshot(this))
                    }
                    .setNegativeButton("取消", null)
                    .create()
                confirmDlg.setOnDismissListener {
                    if (activeUnbindDialog === confirmDlg) activeUnbindDialog = null
                }
                activeUnbindDialog = confirmDlg
                confirmDlg.show()
            }
        }
        val shown = builder.create()
        shown.setOnDismissListener {
            if (activeOpsDiagDialog === shown) activeOpsDiagDialog = null
        }
        parentDialog = shown
        activeOpsDiagDialog = shown
        shown.show()
    }

    private fun showSwitchServerWithFallbackDialog() {
        activeSwitchServerDialog?.dismiss()
        val layout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(22), dp(16), dp(22), dp(8))
        }
        val existingUrls = AgentConfig.getServerUrls(this)
        val inputUrl = EditText(this).apply {
            hint = "服务器地址（每行一个，内网地址放前面优先连接）"
            setText(existingUrls.joinToString("\n"))
            inputType = InputType.TYPE_CLASS_TEXT or
                InputType.TYPE_TEXT_FLAG_MULTI_LINE or
                InputType.TYPE_TEXT_VARIATION_URI
            minLines = 2
            maxLines = 5
            gravity = Gravity.TOP or Gravity.START
        }
        val inputToken = EditText(this).apply {
            hint = "新服务器注册口令（同服务器仅增改地址可留空）"
            setSingleLine(true)
        }
        val note = TextView(this).apply {
            text = "提示：支持填入多个内网/公网地址（每行一个）；原已连通的服务器地址与密钥会自动保存在备用槽，若新地址连续 5 次连接失败将自动回退原服务器。"
            textSize = 12f
            setTextColor(Color.parseColor("#6B7280"))
            setPadding(0, dp(10), 0, 0)
        }
        layout.addView(inputUrl)
        layout.addView(inputToken)
        layout.addView(note)

        val switchDlg = AlertDialog.Builder(this)
            .setTitle("切换服务器 (多地址 / 防失联保护)")
            .setView(layout)
            .setPositiveButton("确认切换") { _, _ ->
                val rawUrls = inputUrl.text?.toString()?.trim().orEmpty()
                val parsedUrls = ServerEndpointSelector.parseServerUrls(rawUrls)
                val newToken = inputToken.text?.toString()?.trim().orEmpty()
                if (parsedUrls.isEmpty()) {
                    Toast.makeText(this, "请输入至少一个有效的服务器地址", Toast.LENGTH_SHORT).show()
                    return@setPositiveButton
                }
                AgentConfig.changeServerUrlsWithFallback(this, parsedUrls, newToken)
                CoreManageService.requestReconnect(this)
                renderSnapshot(CoreManageService.buildSnapshot(this))
                Toast.makeText(this, "已更新目标服务器列表（原服务器已进入防失联保护）", Toast.LENGTH_SHORT).show()
            }
            .setNegativeButton("取消", null)
            .create()
        switchDlg.setOnDismissListener {
            if (activeSwitchServerDialog === switchDlg) activeSwitchServerDialog = null
        }
        activeSwitchServerDialog = switchDlg
        switchDlg.show()
    }

    private fun showNetworkDiagnosticsDialog(rawTargetUrl: String) {
        cancelNetworkDiagnostics()
        activeDiagDialog?.dismiss()

        val targetUrl = rawTargetUrl.trim()
        val container = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(18), dp(12), dp(18), dp(6))
        }

        val tvHeader = TextView(this).apply {
            text = "目标地址: ${targetUrl.ifBlank { "(未填写)" }}\n状态: 正在执行 7 步网络连通性检测..."
            textSize = 12.5f
            setTextColor(Color.parseColor("#374151"))
            setPadding(dp(10), dp(8), dp(10), dp(8))
            setBackgroundColor(Color.parseColor("#F1F5F9"))
        }
        container.addView(
            tvHeader,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            ).apply {
                bottomMargin = dp(10)
            }
        )

        val stepsContainer = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
        }
        val scroll = ScrollView(this).apply {
            addView(stepsContainer)
        }
        container.addView(
            scroll,
            LinearLayout.LayoutParams(
                LinearLayout.LayoutParams.MATCH_PARENT,
                LinearLayout.LayoutParams.WRAP_CONTENT
            )
        )

        var latestSteps: List<NetworkDiagnostics.StepResult> = emptyList()

        fun renderSteps(steps: List<NetworkDiagnostics.StepResult>, finished: Boolean) {
            latestSteps = steps
            val passCount = steps.count { it.status == NetworkDiagnostics.StepStatus.PASS }
            val warnCount = steps.count { it.status == NetworkDiagnostics.StepStatus.WARN }
            val failCount = steps.count { it.status == NetworkDiagnostics.StepStatus.FAIL }
            val runningStep = steps.firstOrNull { it.status == NetworkDiagnostics.StepStatus.RUNNING }

            val statusLine = when {
                !finished && runningStep != null ->
                    "进度: 正在执行第 ${runningStep.stepIndex}/7 步 (${runningStep.title})..."
                !finished ->
                    "进度: 正在准备检测..."
                failCount > 0 ->
                    "结论: 发现 $failCount 项阻断问题 · $warnCount 项警告 · $passCount 项通过"
                warnCount > 0 ->
                    "结论: 核心链路已通，但存在 $warnCount 项干扰警告 · $passCount 项通过"
                else ->
                    "结论: 全部 $passCount 项检测通过，网络链路畅通"
            }
            tvHeader.text = "目标地址: ${targetUrl.ifBlank { "(未填写)" }}\n$statusLine"

            stepsContainer.removeAllViews()
            steps.forEachIndexed { idx, step ->
                val itemBox = LinearLayout(this).apply {
                    orientation = LinearLayout.VERTICAL
                    setPadding(0, dp(8), 0, dp(8))
                }

                val titleRow = LinearLayout(this).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER_VERTICAL
                }
                val tvTitle = TextView(this).apply {
                    text = "${step.status.icon} ${step.stepIndex}. ${step.title}"
                    textSize = 13f
                    setTypeface(null, Typeface.BOLD)
                    setTextColor(Color.parseColor("#111827"))
                }
                titleRow.addView(
                    tvTitle,
                    LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f)
                )
                if (step.latencyMs != null) {
                    val tvLatency = TextView(this).apply {
                        text = "${step.latencyMs}ms"
                        textSize = 11f
                        setTextColor(Color.parseColor("#6B7280"))
                    }
                    titleRow.addView(tvLatency)
                }
                itemBox.addView(titleRow)

                val summaryColor = when (step.status) {
                    NetworkDiagnostics.StepStatus.PASS -> "#15803D"
                    NetworkDiagnostics.StepStatus.WARN -> "#B45309"
                    NetworkDiagnostics.StepStatus.FAIL -> "#B91C1C"
                    NetworkDiagnostics.StepStatus.RUNNING -> "#1677FF"
                    NetworkDiagnostics.StepStatus.PENDING,
                    NetworkDiagnostics.StepStatus.SKIP -> "#6B7280"
                }
                val tvSummary = TextView(this).apply {
                    text = step.summary
                    textSize = 12.5f
                    setTextColor(Color.parseColor(summaryColor))
                    setPadding(dp(20), dp(3), 0, 0)
                }
                itemBox.addView(tvSummary)

                if (step.detail.isNotBlank()) {
                    val tvDetail = TextView(this).apply {
                        text = step.detail
                        textSize = 11.5f
                        setTextColor(Color.parseColor("#4B5563"))
                        setPadding(dp(20), dp(2), 0, 0)
                    }
                    itemBox.addView(tvDetail)
                }

                if (step.suggestion.isNotBlank()) {
                    val tvSuggestion = TextView(this).apply {
                        text = "排查建议：${step.suggestion}"
                        textSize = 11.5f
                        setTextColor(Color.parseColor("#1E40AF"))
                        setBackgroundColor(Color.parseColor("#EFF6FF"))
                        setPadding(dp(8), dp(6), dp(8), dp(6))
                    }
                    itemBox.addView(
                        tvSuggestion,
                        LinearLayout.LayoutParams(
                            LinearLayout.LayoutParams.MATCH_PARENT,
                            LinearLayout.LayoutParams.WRAP_CONTENT
                        ).apply {
                            leftMargin = dp(20)
                            topMargin = dp(4)
                        }
                    )
                }

                stepsContainer.addView(itemBox)

                if (idx < steps.lastIndex) {
                    val divider = View(this).apply {
                        setBackgroundColor(Color.parseColor("#E5E7EB"))
                    }
                    stepsContainer.addView(
                        divider,
                        LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 1)
                    )
                }
            }
        }

        val dialog = AlertDialog.Builder(this)
            .setTitle("网络连通性检测")
            .setView(container)
            .setPositiveButton("关闭", null)
            .setNegativeButton("重新检测", null)
            .setNeutralButton("复制报告", null)
            .create()

        fun startRun() {
            cancelNetworkDiagnostics()
            val snap = CoreManageService.buildSnapshot(this)
            val appCtx = applicationContext
            onDiagPausedByStop = {
                if (!isFinishing && !isDestroyed && dialog.isShowing) {
                    tvHeader.text = "目标地址: ${targetUrl.ifBlank { "(未填写)" }}\n状态: 已切至后台暂停检测，点击「重新检测」重新扫描"
                }
            }
            diagJob = activityScope.launch {
                try {
                    val finalSteps = NetworkDiagnostics.runDiagnostics(
                        context = appCtx,
                        serverUrl = targetUrl,
                        cellularReady = snap.cellularReady
                    ) { progressive ->
                        runOnUiThread {
                            if (!isFinishing && !isDestroyed && dialog.isShowing) {
                                renderSteps(progressive, finished = false)
                            }
                        }
                    }
                    onDiagPausedByStop = null
                    if (!isFinishing && !isDestroyed && dialog.isShowing) {
                        renderSteps(finalSteps, finished = true)
                    }
                } catch (_: CancellationException) {
                    // Expected on dialog dismiss or Activity onStop
                } catch (e: Exception) {
                    onDiagPausedByStop = null
                    if (!isFinishing && !isDestroyed && dialog.isShowing) {
                        tvHeader.text = "目标地址: ${targetUrl.ifBlank { "(未填写)" }}\n检测异常: ${e.message ?: e.javaClass.simpleName}"
                    }
                }
            }
        }

        dialog.setOnDismissListener {
            onDiagPausedByStop = null
            cancelNetworkDiagnostics()
            if (activeDiagDialog === dialog) {
                activeDiagDialog = null
            }
        }

        activeDiagDialog = dialog
        dialog.show()

        dialog.getButton(AlertDialog.BUTTON_NEGATIVE)?.setOnClickListener {
            startRun()
        }
        dialog.getButton(AlertDialog.BUTTON_NEUTRAL)?.setOnClickListener {
            val report = NetworkDiagnostics.formatPlainReport(targetUrl, latestSteps)
            val cm = getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
            if (cm != null) {
                cm.setPrimaryClip(ClipData.newPlainText("PhoneManager网络诊断报告", report))
                Toast.makeText(this, "已复制诊断报告到剪贴板", Toast.LENGTH_SHORT).show()
            } else {
                Toast.makeText(this, "剪贴板服务不可用", Toast.LENGTH_SHORT).show()
            }
        }

        startRun()
    }

    private fun requestEssentialPermissionsIfNeeded() {
        if (EnterprisePolicyManager.isDeviceOwner(this)) return
        val needed = mutableListOf<String>()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            needed.add(Manifest.permission.POST_NOTIFICATIONS)
        }
        if (checkSelfPermission(Manifest.permission.READ_PHONE_STATE) != PackageManager.PERMISSION_GRANTED) {
            needed.add(Manifest.permission.READ_PHONE_STATE)
        }
        if (needed.isNotEmpty()) {
            try {
                requestPermissions(needed.toTypedArray(), 2001)
            } catch (_: Exception) {
            }
        }
    }

    private fun formatBytes(raw: Long): String {
        val bytes = raw.coerceAtLeast(0L)
        return when {
            bytes < 1024L -> "$bytes B"
            bytes < 1024L * 1024L -> String.format(Locale.US, "%.1f KB", bytes / 1024.0)
            bytes < 1024L * 1024L * 1024L -> String.format(Locale.US, "%.1f MB", bytes / (1024.0 * 1024.0))
            else -> String.format(Locale.US, "%.2f GB", bytes / (1024.0 * 1024.0 * 1024.0))
        }
    }

    private fun formatQuotaMb(mb: Long): String = when {
        mb >= 1024L && mb % 1024L == 0L -> "${mb / 1024L} GB"
        mb >= 1024L -> String.format(Locale.US, "%.1f GB", mb / 1024.0)
        else -> "$mb MB"
    }

    private fun formatMbToGb(mb: Long): String = when {
        mb <= 0L -> "--"
        mb < 1024L -> "${mb}M"
        else -> String.format(Locale.US, "%.1fG", mb / 1024.0)
    }
}
