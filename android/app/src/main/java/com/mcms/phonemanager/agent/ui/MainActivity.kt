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
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.view.WindowInsetsController
import android.view.WindowManager
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import kotlin.math.roundToInt
import com.mcms.phonemanager.agent.R
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.CoreManageService
import com.mcms.phonemanager.agent.core.DeviceInfoCollector
import com.mcms.phonemanager.agent.core.NetworkDiagnostics
import com.mcms.phonemanager.agent.core.OemKeepAliveHelper
import com.mcms.phonemanager.agent.core.OtaUpgradeManager
import com.mcms.phonemanager.agent.core.RingLogBuffer
import com.mcms.phonemanager.agent.enterprise.EnterpriseAdminReceiver
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import com.mcms.phonemanager.agent.tunnel.TunnelClient
import org.json.JSONObject

/**
 * Ultra-clean, zero-bloat single-screen native [Activity] (NO AppCompat, NO Material, NO ConstraintLayout).
 *
 * Lifecycle discipline:
 * - Registers in-process state listener strictly in [onStart] and unregisters in [onStop].
 * - Never leaks Activity context to any singleton or background service.
 * - Enrollment form automatically collapses & locks once bound to prevent employee tampering.
 * - Long-pressing the version row opens a compact ops diagnostics / unbind dialog.
 */
class MainActivity : Activity() {

    private lateinit var svMainRoot: ScrollView
    private lateinit var tvDeviceTitle: TextView
    private lateinit var tvDeviceSubtitle: TextView
    private lateinit var viewStatusDot: View
    private lateinit var tvOnlineStatus: TextView
    private lateinit var tvModeBadge: TextView

    private lateinit var cardEnroll: LinearLayout
    private lateinit var etServerUrl: EditText
    private lateinit var etEnrollToken: EditText
    private lateinit var btnConnect: Button
    private lateinit var btnNetworkDiag: Button
    private lateinit var tvEnrollError: TextView

    private val activityScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var diagJob: Job? = null
    private var activeDiagDialog: AlertDialog? = null
    private var activeOtaDialog: AlertDialog? = null
    private var onDiagPausedByStop: (() -> Unit)? = null

    private var checkingUpdate: Boolean = false
    private var pendingManualOtaRelease: JSONObject? = null
    private var waitingUnknownSourcesPermission: Boolean = false
    private var awaitingManualOtaResult: Boolean = false
    private var lastShownOtaErrorSeq: Long = -1L

    private lateinit var rowKeepAlive: LinearLayout
    private lateinit var tvKeepAliveBadge: TextView

    private lateinit var rowAccessibility: LinearLayout
    private lateinit var tvAccessibilityBadge: TextView

    private lateinit var rowCellular: LinearLayout
    private lateinit var tvCellularBadge: TextView

    private lateinit var rowVersion: LinearLayout
    private lateinit var tvVersionDesc: TextView
    private lateinit var tvVersionBadge: TextView

    private lateinit var tvFooterHint: TextView

    private val stateListener: (CoreManageService.UiSnapshot) -> Unit = { snap ->
        runOnUiThread { renderSnapshot(snap) }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        configureEdgeToEdgeAndSystemBars()
        setContentView(R.layout.activity_main)

        bindViews()
        applySafeWindowInsets()
        handleEnterpriseProvisioningIntent(intent)
        setupInteractions()
        requestEssentialPermissionsIfNeeded()

        if (AgentConfig.getServerUrl(this).isNotBlank()) {
            CoreManageService.start(this)
        }
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        handleEnterpriseProvisioningIntent(intent)
    }

    override fun onStart() {
        super.onStart()
        OtaUpgradeManager.attachForegroundActivity(this)
        CoreManageService.addUiListener(stateListener)
        renderSnapshot(CoreManageService.buildSnapshot(this))
    }

    override fun onResume() {
        super.onResume()
        maybeResumePendingManualOtaAfterPermission()
    }

    override fun onStop() {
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
        onDiagPausedByStop = null
        cancelNetworkDiagnostics()
        activeDiagDialog?.dismiss()
        activeDiagDialog = null
        activeOtaDialog?.dismiss()
        activeOtaDialog = null
        pendingManualOtaRelease = null
        waitingUnknownSourcesPermission = false
        activityScope.cancel()
        super.onDestroy()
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
        val extraHorizontalPx = dp(20)
        val extraTopPx = dp(20)
        val extraBottomPx = dp(28)
        val fallbackTopPx = readFallbackStatusBarHeightPx()

        // Apply sensible initial safe padding immediately before first insets callback arrives.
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
        tvDeviceTitle = findViewById(R.id.tv_device_title)
        tvDeviceSubtitle = findViewById(R.id.tv_device_subtitle)
        viewStatusDot = findViewById(R.id.view_status_dot)
        tvOnlineStatus = findViewById(R.id.tv_online_status)
        tvModeBadge = findViewById(R.id.tv_mode_badge)

        cardEnroll = findViewById(R.id.card_enroll)
        etServerUrl = findViewById(R.id.et_server_url)
        etEnrollToken = findViewById(R.id.et_enroll_token)
        btnConnect = findViewById(R.id.btn_connect)
        btnNetworkDiag = findViewById(R.id.btn_network_diag)
        tvEnrollError = findViewById(R.id.tv_enroll_error)

        rowKeepAlive = findViewById(R.id.row_keepalive)
        tvKeepAliveBadge = findViewById(R.id.tv_keepalive_badge)

        rowAccessibility = findViewById(R.id.row_accessibility)
        tvAccessibilityBadge = findViewById(R.id.tv_accessibility_badge)

        rowCellular = findViewById(R.id.row_cellular)
        tvCellularBadge = findViewById(R.id.tv_cellular_badge)

        rowVersion = findViewById(R.id.row_version)
        tvVersionDesc = findViewById(R.id.tv_version_desc)
        tvVersionBadge = findViewById(R.id.tv_version_badge)

        tvFooterHint = findViewById(R.id.tv_footer_hint)

        // Pre-fill server URL / token if injected via BuildConfig or USB provisioning
        val savedUrl = AgentConfig.getServerUrl(this)
        if (savedUrl.isNotBlank()) etServerUrl.setText(savedUrl)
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

    private fun setupInteractions() {
        btnConnect.setOnClickListener {
            val url = etServerUrl.text?.toString()?.trim() ?: ""
            val token = etEnrollToken.text?.toString()?.trim() ?: ""
            if (url.isBlank() || token.isBlank()) {
                showEnrollError("请填写服务器地址和设备注册口令")
                return@setOnClickListener
            }
            tvEnrollError.visibility = View.GONE
            btnConnect.isEnabled = false
            btnConnect.text = "正在连接..."

            AgentConfig.setServerUrl(this, url)
            AgentConfig.setEnrollmentToken(this, token)
            CoreManageService.start(this, triggerEnroll = false)

            // Wait briefly for service instance if just starting
            val svc = CoreManageService.getInstance()
            if (svc != null) {
                svc.enrollWithCredentials(url, token) { ok, msg ->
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
            val targetUrl = etServerUrl.text?.toString()?.trim().orEmpty()
                .ifBlank { AgentConfig.getServerUrl(this) }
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
            if (currentSnap.otaPhase == OtaUpgradeManager.STATE_DOWNLOADING ||
                currentSnap.otaPhase == OtaUpgradeManager.STATE_DOWNLOADED
            ) {
                val hint = currentSnap.otaMessage.ifBlank { "正在下载更新 (${currentSnap.otaProgress}%)..." }
                Toast.makeText(this, hint, Toast.LENGTH_SHORT).show()
                return@setOnClickListener
            }
            if (checkingUpdate) return@setOnClickListener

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

        val openOpsDialog = View.OnLongClickListener {
            showDiagnosticDialog()
            true
        }
        rowVersion.setOnLongClickListener(openOpsDialog)
        tvFooterHint.setOnLongClickListener(openOpsDialog)
    }

    private fun renderSnapshot(snap: CoreManageService.UiSnapshot) {
        val displayTitle = if (snap.assetCode.isNotBlank()) {
            "${snap.deviceName} · ${snap.assetCode}"
        } else {
            snap.deviceName
        }
        tvDeviceTitle.text = displayTitle
        tvDeviceSubtitle.text = "UUID: ${snap.deviceUuid}"

        // Online indicator dot & text
        when {
            !snap.enrolled -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_amber)
                tvOnlineStatus.text = "未绑定"
                tvOnlineStatus.setTextColor(Color.parseColor("#B45309"))
            }
            snap.tunnelState == TunnelClient.STATE_CONNECTED -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_green)
                val connSuffix = if (snap.activeConnections > 0) " (${snap.activeConnections}流)" else ""
                tvOnlineStatus.text = "运行正常$connSuffix"
                tvOnlineStatus.setTextColor(Color.parseColor("#15803D"))
            }
            snap.tunnelState == TunnelClient.STATE_CONNECTING || snap.enrolling -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_amber)
                tvOnlineStatus.text = "连接中"
                tvOnlineStatus.setTextColor(Color.parseColor("#B45309"))
            }
            else -> {
                viewStatusDot.setBackgroundResource(R.drawable.dot_red)
                tvOnlineStatus.text = "重连中"
                tvOnlineStatus.setTextColor(Color.parseColor("#B91C1C"))
            }
        }

        // Enterprise vs Standard badge
        if (snap.enterpriseMode) {
            tvModeBadge.text = "企业专机 (Device Owner)"
            tvModeBadge.setBackgroundResource(R.drawable.pill_enterprise)
            tvModeBadge.setTextColor(Color.parseColor("#1D4ED8"))
        } else {
            tvModeBadge.text = "标准模式"
            tvModeBadge.setBackgroundResource(R.drawable.pill_standard)
            tvModeBadge.setTextColor(Color.parseColor("#475569"))
        }

        // Collapse & lock enrollment form once bound
        cardEnroll.visibility = if (snap.enrolled) View.GONE else View.VISIBLE

        // Health row 1: Battery & OEM Keep-Alive
        applyPill(tvKeepAliveBadge, snap.batteryWhitelisted, "已就绪", "去开启")

        // Health row 2: Accessibility Service
        applyPill(tvAccessibilityBadge, snap.accessibilityEnabled, "已开启", "去开启")

        // Health row 3: 4G/5G Cellular Proxy NIC
        applyPill(tvCellularBadge, snap.cellularReady, "已就绪", "未就绪")

        // Health row 4: Agent Version + live OTA progress/diagnostic status
        renderVersionRow(snap)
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
                tvVersionDesc.text = "$baseLine\n${snap.otaMessage.ifBlank { "下载校验完成，准备安装..." }}"
                tvVersionDesc.setTextColor(Color.parseColor("#1677FF"))
                if (!checkingUpdate) {
                    tvVersionBadge.text = "准备安装"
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
                    tvVersionBadge.text = "重新检查"
                    tvVersionBadge.setBackgroundResource(R.drawable.pill_warn)
                    tvVersionBadge.setTextColor(Color.parseColor("#B45309"))
                }
                if (awaitingManualOtaResult && snap.otaUpdateSeq != lastShownOtaErrorSeq && !isFinishing && !isDestroyed) {
                    awaitingManualOtaResult = false
                    lastShownOtaErrorSeq = snap.otaUpdateSeq
                    activeOtaDialog?.dismiss()
                    activeOtaDialog = AlertDialog.Builder(this)
                        .setTitle("客户端更新失败")
                        .setMessage(errMsg)
                        .setPositiveButton("我知道了", null)
                        .show()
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

    private fun maybeResumePendingManualOtaAfterPermission() {
        if (!waitingUnknownSourcesPermission) return
        val release = pendingManualOtaRelease ?: run {
            waitingUnknownSourcesPermission = false
            return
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

    private fun showEnrollError(msg: String) {
        tvEnrollError.text = msg
        tvEnrollError.visibility = View.VISIBLE
    }

    private fun showDiagnosticDialog() {
        val snap = CoreManageService.buildSnapshot(this)
        val logs = RingLogBuffer.snapshot(30)
        val sb = StringBuilder()
        sb.append("当前服务器: ").append(snap.serverUrl.ifBlank { "(未配置)" }).append('\n')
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
        if (snap.statusDetail.isNotBlank()) sb.append(" · ").append(snap.statusDetail)
        if (snap.otaPhase.isNotBlank()) {
            sb.append("\nOTA: ").append(snap.otaPhase)
            if (snap.otaMessage.isNotBlank()) sb.append(" · ").append(snap.otaMessage)
        }
        sb.append("\n4G网卡: ").append(if (snap.cellularReady) "就绪" else "未就绪")
            .append(" | 企业模式: ").append(if (snap.enterpriseMode) "是" else "否")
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
                AlertDialog.Builder(this)
                    .setTitle("确认解除绑定？")
                    .setMessage("解绑后将清除服务器密钥（含备用回退槽）并断开连接，需重新输入注册口令。")
                    .setPositiveButton("确认解绑") { _, _ ->
                        CoreManageService.requestUnbind(this)
                        renderSnapshot(CoreManageService.buildSnapshot(this))
                    }
                    .setNegativeButton("取消", null)
                    .show()
            }
        }
        parentDialog = builder.show()
    }

    private fun showSwitchServerWithFallbackDialog() {
        val layout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(22), dp(16), dp(22), dp(8))
        }
        val inputUrl = EditText(this).apply {
            hint = "新服务器地址 (如 https://pm-new.example.com)"
            setText(AgentConfig.getServerUrl(this@MainActivity))
            setSingleLine(true)
        }
        val inputToken = EditText(this).apply {
            hint = "新服务器注册口令 (Enrollment Token)"
            setSingleLine(true)
        }
        val note = TextView(this).apply {
            text = "提示：原已连通的服务器地址与密钥会自动保存在备用槽，若新地址连续 5 次连接失败将自动回退原服务器。"
            textSize = 12f
            setTextColor(Color.parseColor("#6B7280"))
            setPadding(0, dp(10), 0, 0)
        }
        layout.addView(inputUrl)
        layout.addView(inputToken)
        layout.addView(note)

        AlertDialog.Builder(this)
            .setTitle("切换服务器 (防失联保护)")
            .setView(layout)
            .setPositiveButton("确认切换") { _, _ ->
                val newUrl = inputUrl.text?.toString()?.trim().orEmpty()
                val newToken = inputToken.text?.toString()?.trim().orEmpty()
                if (newUrl.isBlank()) {
                    Toast.makeText(this, "请输入新服务器地址", Toast.LENGTH_SHORT).show()
                    return@setPositiveButton
                }
                AgentConfig.changeServerUrlWithFallback(this, newUrl, newToken)
                CoreManageService.requestReconnect(this)
                renderSnapshot(CoreManageService.buildSnapshot(this))
                Toast.makeText(this, "已切换目标地址（原服务器已进入防失联保护）", Toast.LENGTH_SHORT).show()
            }
            .setNegativeButton("取消", null)
            .show()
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
}
