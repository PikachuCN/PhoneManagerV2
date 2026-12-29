package com.mcms.phonemanager.agent.core

import android.Manifest
import android.app.ActivityManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.wifi.WifiManager
import android.os.BatteryManager
import android.os.Build
import android.os.Environment
import android.os.StatFs
import android.os.SystemClock
import android.telephony.CellInfoGsm
import android.telephony.CellInfoLte
import android.telephony.CellInfoNr
import android.telephony.CellInfoWcdma
import android.telephony.TelephonyManager
import android.util.DisplayMetrics
import android.view.WindowManager
import com.mcms.phonemanager.agent.BuildConfig
import com.mcms.phonemanager.agent.accessibility.AgentAccessibilityService
import com.mcms.phonemanager.agent.enterprise.EnterprisePolicyManager
import com.mcms.phonemanager.agent.ime.ImeController
import com.mcms.phonemanager.agent.tunnel.CellularNetworkBinder
import com.mcms.phonemanager.agent.tunnel.NioProxyEngine
import org.json.JSONObject
import java.io.BufferedReader
import java.io.File
import java.io.FileReader
import java.net.Inet4Address
import java.net.InetSocketAddress
import java.net.NetworkInterface
import java.net.Socket

/**
 * Zero-AndroidX hardware, telemetry, and local `adbd` port collector.
 * Strictly aligned with Go server v2 `POST /api/v1/agent/enroll` and `heartbeat` JSON schemas.
 */
object DeviceInfoCollector {

    @Volatile private var heartbeatTick = 0L
    @Volatile private var cachedApproxLoc: LocationCollector.LocationData? = null
    @Volatile private var cachedAppListHash: String = ""
    @Volatile private var cachedImei1: String = ""
    @Volatile private var cachedSerial: String = ""

    data class LocalAdbInfo(
        val port: Int,
        val mode: String, // "tcpip" | "tls" | "none"
        val tlsPort: Int = 0
    ) {
        val listening: Boolean get() = port > 0
    }

    data class BatteryExtras(
        val level: Int,
        val status: String,
        val plugged: String,
        val temperatureTenths: Int,
        val voltageMv: Int
    ) {
        val isCharging: Boolean get() = status == "charging" || status == "full" || plugged != "none"
        val temperatureC: Double get() = if (temperatureTenths > 0) temperatureTenths / 10.0 else 0.0
    }

    /** Builds the enrollment JSON payload for `POST /api/v1/agent/enroll`. */
    fun buildEnrollPayload(context: Context, enrollmentToken: String): JSONObject {
        val (imei1, imei2) = getImeis(context)
        val savedName = AgentConfig.getDeviceName(context)
        val defaultName = savedName.ifBlank { "${Build.BRAND ?: ""} ${Build.MODEL ?: ""}".trim() }
        val rom = RomInfoDetector.detect()
        return JSONObject().apply {
            put("deviceUuid", AgentConfig.getDeviceUuid(context))
            put("enrollmentToken", enrollmentToken)
            put("name", defaultName)
            put("manufacturer", Build.MANUFACTURER ?: "")
            put("brand", Build.BRAND ?: "")
            put("model", Build.MODEL ?: "")
            put("cpuModel", getCpuInfo())
            put("cpuAbi", getPrimaryAbi())
            put("androidVersion", Build.VERSION.RELEASE ?: "")
            put("sdkInt", Build.VERSION.SDK_INT)
            put("osName", rom.osName)
            put("osVersion", rom.osVersion)
            put("osBuild", rom.osBuild)
            put("imeEnabled", ImeController.isImeEnabled(context))
            put("imeActive", ImeController.isImeSelected(context))
            put("imeAutoSwitch", ImeController.canAutoSwitchIme(context))
            put("totalRamMb", getMemoryTotalMb(context))
            put("totalStorageGb", (getStorageTotalMb() / 1024L).toInt())
            put("screenResolution", getResolution(context))
            put("imei", imei1)
            put("imei2", imei2)
            put("meid", getMeid(context))
            put("serialNumber", getSerialNumber(context))
            put("macAddress", "")
            put("agentVersionCode", getAgentVersionCode(context))
            put("agentVersionName", getAgentVersionName(context))
            put("isEnterpriseMode", EnterprisePolicyManager.isDeviceOwner(context))
        }
    }

    /** Builds the periodic heartbeat JSON payload sent over CONTROL_RPC stream (`0x03`). */
    fun buildHeartbeatPayload(
        context: Context,
        cellularBinder: CellularNetworkBinder?,
        proxyEngine: NioProxyEngine?,
        otaManager: OtaUpgradeManager?,
        activeStreams: Int = 0,
        preciseLocation: LocationCollector.LocationData? = null,
        lightMode: Boolean = false,
        onCellularTransport: Boolean = false,
        forceEmptyConfigHash: Boolean = false
    ): JSONObject {
        heartbeatTick++
        val everyN = AgentConfig.getRemoteLong(context, "location.everyNHeartbeats", 3L).coerceIn(1L, 100L)
        val expensiveTick = (heartbeatTick - 1L) % everyN == 0L

        val loc = when {
            preciseLocation != null -> preciseLocation
            lightMode -> null
            expensiveTick -> {
                val fresh = LocationCollector.getApproximateLocation(context)
                if (fresh != null) cachedApproxLoc = fresh
                fresh ?: cachedApproxLoc
            }
            else -> cachedApproxLoc
        }

        if (expensiveTick || cachedAppListHash.isEmpty()) {
            cachedAppListHash = PackageListCollector.computeHash(context)
        }

        val battery = getBatteryExtras(context)
        val security = SecurityAuditCollector.collect(context)
        val cellularTrafficMode = onCellularTransport || !isWifiConnected(context)
        val traffic = TrafficStatsTracker.snapshotDeltas(
            context = context,
            totalProxyBytesIn = proxyEngine?.proxyBytesIn?.get() ?: 0L,
            totalProxyBytesOut = proxyEngine?.proxyBytesOut?.get() ?: 0L,
            onCellularTransport = cellularTrafficMode
        )
        val adbInfo = detectLocalAdbInfo(if (lightMode) null else context)
        val cellularReady = cellularBinder?.isCellularReady() ?: false
        val publicIp = AgentConfig.getCachedPublicIp(context)
        val carrierName = getCarrier(context)
        val rom = RomInfoDetector.detect()

        return JSONObject().apply {
            put("heartbeatSeq", AgentConfig.nextHeartbeatSeq(context))
            put("androidVersion", Build.VERSION.RELEASE ?: "")
            put("sdkInt", Build.VERSION.SDK_INT)
            put("osName", rom.osName)
            put("osVersion", rom.osVersion)
            put("osBuild", rom.osBuild)
            put("imeEnabled", ImeController.isImeEnabled(context))
            put("imeActive", ImeController.isImeSelected(context))
            put("imeAutoSwitch", ImeController.canAutoSwitchIme(context))
            put("batteryLevel", battery.level)
            put("isCharging", battery.isCharging)
            put("batteryTemp", battery.temperatureC)
            put("memoryUsedMb", getMemoryUsedMb(context))
            put("memoryTotalMb", getMemoryTotalMb(context))
            put("storageUsedGb", getStorageUsedMb() / 1024.0)
            put("signalStrength", if (lightMode || !expensiveTick) getSignalStrengthFast(context) else getSignalStrength(context))
            put("networkType", getNetworkType(context))
            put("cellularReady", cellularReady)
            put("wifiSsid", getWifiSsid(context))
            put("localIp", getLocalIpv4())
            put("publicIp", publicIp?.ip ?: "")
            put("simState", getSimState(context))
            put("carrier", carrierName)
            put("simOperator", getSimOperatorCode(context))
            put("phoneNumber", getPhoneNumber(context))
            put("latitude", loc?.latitude ?: 0.0)
            put("longitude", loc?.longitude ?: 0.0)
            put("adbdListening", adbInfo.listening)
            put("adbdPort", adbInfo.port)
            put("adbdMode", adbInfo.mode)
            put("adbdTlsPort", adbInfo.tlsPort)
            put("accessibilityEnabled", AgentAccessibilityService.isRunning())
            put("vpnActive", security.vpnActive)
            put("adbEnabled", security.adbEnabled)
            put("devOptionsEnabled", security.devOptionsEnabled)
            put("screenLockSecure", security.screenLockSecure)
            put("rootLikely", security.rootLikely)
            put("isEnterpriseMode", security.isDeviceOwner)
            put("agentVersionCode", getAgentVersionCode(context))
            put("agentVersionName", getAgentVersionName(context))
            put("appListHash", cachedAppListHash)
            put("proxyRunning", proxyEngine != null)
            put("activeStreams", activeStreams)
            put("agentTxDelta", traffic.agentTxDelta)
            put("agentRxDelta", traffic.agentRxDelta)
            put("agentCellularBytesDelta", traffic.agentCellularDelta)
            put("mobileTxDelta", traffic.mobileTxDelta)
            put("mobileRxDelta", traffic.mobileRxDelta)
            put("wifiTxDelta", traffic.wifiTxDelta)
            put("wifiRxDelta", traffic.wifiRxDelta)
            put("proxyTxDelta", traffic.proxyTxDelta)
            put("proxyRxDelta", traffic.proxyRxDelta)
            put("apkDownloadBytesDelta", traffic.otaBytesDelta)
            put("logUploadBytesDelta", traffic.logBytesDelta)
            put("supportsSyncBundle", true)
            put("remoteConfigHash", if (forceEmptyConfigHash) "" else AgentConfig.getRemoteConfigHash(context))
            val pendingApk = otaManager?.currentPendingApkJson()
            if (pendingApk != null) {
                put("pendingApk", pendingApk)
            }
        }
    }

    /**
     * Detects local `adbd` listening state & mode:
     * 1. Fast probe of default `127.0.0.1:5555` (`adbdMode = "tcpip"`).
     * 2. Native [WirelessAdbDiscoverer] verified wireless debugging port (`adbdMode = "tls"`).
     * 3. Legacy `/proc/net/tcp` fallback only if both above return 0.
     */
    fun detectLocalAdbInfo(context: Context? = null): LocalAdbInfo {
        if (probeLocalPort(5555)) {
            val aliveTls = WirelessAdbDiscoverer.getAliveConnectPort(null)
            return LocalAdbInfo(port = 5555, mode = "tcpip", tlsPort = aliveTls)
        }
        val tlsPort = WirelessAdbDiscoverer.getAliveConnectPort(context)
        if (tlsPort > 0) {
            return LocalAdbInfo(port = tlsPort, mode = "tls", tlsPort = tlsPort)
        }
        val candidates = scanProcNetTcpListeningPorts()
        for (port in candidates) {
            if (port == 5555 && probeLocalPort(5555)) {
                return LocalAdbInfo(port = 5555, mode = "tcpip", tlsPort = 0)
            }
            if (port in 30000..49999 && probeLocalPort(port)) {
                return LocalAdbInfo(port = port, mode = "tls", tlsPort = port)
            }
        }
        return LocalAdbInfo(port = 0, mode = "none", tlsPort = 0)
    }

    /**
     * Scans local TCP listening sockets for `adbd`:
     * 1. Fast probe of default `127.0.0.1:5555` (`adb tcpip 5555`).
     * 2. Native [WirelessAdbDiscoverer] wireless TLS port.
     * 3. Fallback scan of `/proc/net/tcp` & `/proc/net/tcp6` when both return 0.
     */
    fun scanLocalAdbPort(context: Context? = null): Int = detectLocalAdbInfo(context).port

    private fun probeLocalPort(port: Int): Boolean {
        return try {
            Socket().use { sock ->
                sock.connect(InetSocketAddress("127.0.0.1", port), 400)
                sock.isConnected
            }
        } catch (_: Exception) {
            false
        }
    }

    private fun scanProcNetTcpListeningPorts(): List<Int> {
        val ports = mutableListOf<Int>()
        for (path in arrayOf("/proc/net/tcp", "/proc/net/tcp6")) {
            val file = File(path)
            if (!file.canRead()) continue
            try {
                BufferedReader(FileReader(file)).useLines { lines ->
                    lines.drop(1).forEach { line ->
                        val parts = line.trim().split(Regex("\\s+"))
                        if (parts.size >= 4 && parts[3] == "0A") {
                            val portHex = parts[1].substringAfter(':', "")
                            val port = portHex.toIntOrNull(16)
                            if (port != null && port > 1024) {
                                ports.add(port)
                            }
                        }
                    }
                }
            } catch (_: Exception) {
            }
        }
        return ports.distinct()
    }

    fun getAgentVersionName(context: Context): String {
        return try {
            context.packageManager.getPackageInfo(context.packageName, 0).versionName ?: BuildConfig.VERSION_NAME
        } catch (_: Exception) {
            BuildConfig.VERSION_NAME
        }
    }

    fun getAgentVersionCode(context: Context): Int {
        return try {
            val pi = context.packageManager.getPackageInfo(context.packageName, 0)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) pi.longVersionCode.toInt()
            else @Suppress("DEPRECATION") pi.versionCode
        } catch (_: Exception) {
            BuildConfig.VERSION_CODE
        }
    }

    fun getPrimaryAbi(): String = try {
        Build.SUPPORTED_ABIS.firstOrNull() ?: ""
    } catch (_: Throwable) {
        ""
    }

    private fun getImeis(context: Context): Pair<String, String> {
        return try {
            if (context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) != PackageManager.PERMISSION_GRANTED) {
                return Pair("", "")
            }
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            val imei1 = try { tm.getImei(0) ?: "" } catch (_: Throwable) { "" }
            val imei2 = try { tm.getImei(1) ?: "" } catch (_: Throwable) { "" }
            Pair(imei1, imei2)
        } catch (_: Throwable) {
            Pair("", "")
        }
    }

    private fun getMeid(context: Context): String {
        return try {
            if (context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) != PackageManager.PERMISSION_GRANTED) {
                return ""
            }
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            tm.meid ?: ""
        } catch (_: Throwable) {
            ""
        }
    }

    fun getModelDisplay(marketName: String = ""): String {
        val m = marketName.trim()
        if (m.isNotEmpty()) return m
        val brand = (Build.BRAND ?: "").trim()
        val model = (Build.MODEL ?: "").trim()
        if (brand.isEmpty()) return model
        if (model.isEmpty()) return brand
        return if (model.startsWith(brand, ignoreCase = true)) model else "$brand $model"
    }

    fun getAndroidVersionDisplay(): String {
        val rel = (Build.VERSION.RELEASE ?: "").trim()
        val androidPart = if (rel.isNotEmpty()) {
            "Android $rel (API ${Build.VERSION.SDK_INT})"
        } else {
            "API ${Build.VERSION.SDK_INT}"
        }
        val rom = RomInfoDetector.detect()
        return if (rom.osName.isNotBlank() && !rom.osName.equals("Android", ignoreCase = true)) {
            "${rom.displayShort()} · $androidPart"
        } else {
            androidPart
        }
    }

    fun getPrimaryImei(context: Context): String {
        if (cachedImei1.isNotEmpty()) return cachedImei1
        val found = getImeis(context).first
        if (found.isNotEmpty()) cachedImei1 = found
        return found
    }

    fun getSerialNumber(context: Context): String {
        if (cachedSerial.isNotEmpty()) return cachedSerial
        val found = try {
            if (context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) == PackageManager.PERMISSION_GRANTED) {
                Build.getSerial()?.takeIf { it.isNotBlank() && !it.equals("unknown", ignoreCase = true) } ?: ""
            } else ""
        } catch (_: Throwable) {
            ""
        }
        if (found.isNotEmpty()) cachedSerial = found
        return found
    }

    fun getPhoneNumber(context: Context): String {
        return try {
            if (context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) == PackageManager.PERMISSION_GRANTED) {
                val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
                @Suppress("DEPRECATION")
                tm.line1Number ?: ""
            } else ""
        } catch (_: Throwable) {
            ""
        }
    }

    private fun getResolution(context: Context): String {
        return try {
            val wm = context.getSystemService(Context.WINDOW_SERVICE) as WindowManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val b = wm.currentWindowMetrics.bounds
                "${b.width()}x${b.height()}"
            } else {
                val dm = DisplayMetrics()
                @Suppress("DEPRECATION")
                wm.defaultDisplay.getRealMetrics(dm)
                "${dm.widthPixels}x${dm.heightPixels}"
            }
        } catch (_: Exception) {
            ""
        }
    }

    private fun getCpuInfo(): String {
        val hw = Build.HARDWARE ?: ""
        val board = Build.BOARD ?: ""
        return if (hw.isNotEmpty() && board.isNotEmpty()) "$hw ($board)" else hw.ifEmpty { board }
    }

    fun getCarrier(context: Context): String {
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            tm.networkOperatorName?.takeIf { it.isNotEmpty() } ?: tm.simOperatorName ?: ""
        } catch (_: Exception) {
            ""
        }
    }

    fun getSimOperatorCode(context: Context): String {
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            tm.simOperator ?: ""
        } catch (_: Exception) {
            ""
        }
    }

    fun getSimState(context: Context): String {
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            when (tm.simState) {
                TelephonyManager.SIM_STATE_READY -> "READY"
                TelephonyManager.SIM_STATE_ABSENT -> "ABSENT"
                TelephonyManager.SIM_STATE_PIN_REQUIRED -> "PIN_REQUIRED"
                TelephonyManager.SIM_STATE_PUK_REQUIRED -> "PUK_REQUIRED"
                TelephonyManager.SIM_STATE_NETWORK_LOCKED -> "NETWORK_LOCKED"
                TelephonyManager.SIM_STATE_NOT_READY -> "NOT_READY"
                TelephonyManager.SIM_STATE_PERM_DISABLED -> "PERM_DISABLED"
                TelephonyManager.SIM_STATE_CARD_IO_ERROR -> "CARD_IO_ERROR"
                TelephonyManager.SIM_STATE_CARD_RESTRICTED -> "CARD_RESTRICTED"
                else -> "UNKNOWN"
            }
        } catch (_: Exception) {
            "UNKNOWN"
        }
    }

    @Suppress("DEPRECATION")
    fun getWifiSsid(context: Context): String {
        return try {
            if (!isWifiConnected(context)) return ""
            val wm = context.applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
                ?: return ""
            val raw = wm.connectionInfo?.ssid ?: return ""
            if (raw == "<unknown ssid>" || raw == "0x") "" else raw.trim('"')
        } catch (_: Exception) {
            ""
        }
    }

    fun getLocalIpv4(): String {
        return try {
            val interfaces = NetworkInterface.getNetworkInterfaces() ?: return ""
            var wlanSiteLocal = ""
            var anySiteLocal = ""
            var firstIpv4 = ""
            while (interfaces.hasMoreElements()) {
                val iface = interfaces.nextElement()
                if (!iface.isUp || iface.isLoopback) continue
                val ifaceName = (iface.name ?: "").lowercase()
                val addrs = iface.inetAddresses
                while (addrs.hasMoreElements()) {
                    val addr = addrs.nextElement()
                    if (!addr.isLoopbackAddress && addr is Inet4Address) {
                        val host = addr.hostAddress
                        if (host.isNullOrBlank()) continue
                        if (firstIpv4.isEmpty()) firstIpv4 = host
                        if (addr.isSiteLocalAddress) {
                            if (anySiteLocal.isEmpty()) anySiteLocal = host
                            if (wlanSiteLocal.isEmpty() && (ifaceName.startsWith("wlan") || ifaceName.startsWith("eth"))) {
                                wlanSiteLocal = host
                            }
                        }
                    }
                }
            }
            wlanSiteLocal.ifEmpty { anySiteLocal.ifEmpty { firstIpv4 } }
        } catch (_: Exception) {
            ""
        }
    }

    fun getBatteryExtras(context: Context): BatteryExtras {
        val intent = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            ?: return BatteryExtras(-1, "unknown", "none", -1, -1)
        val level = intent.getIntExtra(BatteryManager.EXTRA_LEVEL, -1)
        val scale = intent.getIntExtra(BatteryManager.EXTRA_SCALE, -1)
        val pct = if (scale > 0 && level >= 0) (level * 100 / scale) else -1

        val status = when (intent.getIntExtra(BatteryManager.EXTRA_STATUS, BatteryManager.BATTERY_STATUS_UNKNOWN)) {
            BatteryManager.BATTERY_STATUS_CHARGING -> "charging"
            BatteryManager.BATTERY_STATUS_DISCHARGING -> "discharging"
            BatteryManager.BATTERY_STATUS_NOT_CHARGING -> "not_charging"
            BatteryManager.BATTERY_STATUS_FULL -> "full"
            else -> "unknown"
        }
        val plugged = when (intent.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0)) {
            BatteryManager.BATTERY_PLUGGED_AC -> "ac"
            BatteryManager.BATTERY_PLUGGED_USB -> "usb"
            BatteryManager.BATTERY_PLUGGED_WIRELESS -> "wireless"
            else -> "none"
        }
        val temp = intent.getIntExtra(BatteryManager.EXTRA_TEMPERATURE, -1)
        val voltage = intent.getIntExtra(BatteryManager.EXTRA_VOLTAGE, -1)
        return BatteryExtras(pct, status, plugged, temp, voltage)
    }

    fun getSignalDbm(context: Context): Int {
        val fast = getSignalStrengthFast(context)
        return if (fast > -999) fast else getSignalStrength(context)
    }

    private fun getSignalStrengthFast(context: Context): Int {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return -999
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            tm.signalStrength?.cellSignalStrengths
                ?.map { it.dbm }
                ?.filter { it in -149..-1 }
                ?.maxOrNull() ?: -999
        } catch (_: Exception) {
            -999
        }
    }

    private fun getSignalStrength(context: Context): Int {
        val fast = getSignalStrengthFast(context)
        if (fast > -999) return fast
        return try {
            val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
            @Suppress("MissingPermission")
            val cells = tm.allCellInfo ?: return -999
            var fallback = -999
            for (info in cells) {
                val dbm = when {
                    info is CellInfoLte -> info.cellSignalStrength.dbm
                    info is CellInfoGsm -> info.cellSignalStrength.dbm
                    info is CellInfoWcdma -> info.cellSignalStrength.dbm
                    Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q && info is CellInfoNr ->
                        info.cellSignalStrength.dbm
                    else -> continue
                }
                if (dbm !in -149..-1) continue
                if (info.isRegistered) return dbm
                if (fallback == -999) fallback = dbm
            }
            fallback
        } catch (_: Exception) {
            -999
        }
    }

    fun getNetworkType(context: Context): String {
        return try {
            val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            val net = cm.activeNetwork ?: return "none"
            val caps = cm.getNetworkCapabilities(net) ?: return "unknown"
            when {
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "WiFi"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> {
                    val tm = context.getSystemService(Context.TELEPHONY_SERVICE) as TelephonyManager
                    @Suppress("MissingPermission", "DEPRECATION")
                    when (tm.dataNetworkType) {
                        TelephonyManager.NETWORK_TYPE_NR -> "5G"
                        TelephonyManager.NETWORK_TYPE_LTE -> "4G"
                        TelephonyManager.NETWORK_TYPE_HSDPA,
                        TelephonyManager.NETWORK_TYPE_HSUPA,
                        TelephonyManager.NETWORK_TYPE_UMTS -> "3G"
                        else -> "Cellular"
                    }
                }
                caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "Ethernet"
                else -> "unknown"
            }
        } catch (_: Exception) {
            "unknown"
        }
    }

    fun isWifiConnected(context: Context): Boolean {
        return try {
            val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            val net = cm.activeNetwork ?: return false
            val caps = cm.getNetworkCapabilities(net) ?: return false
            caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
        } catch (_: Exception) {
            false
        }
    }

    fun getStorageTotalMb(): Long {
        return try {
            val stat = StatFs(Environment.getDataDirectory().path)
            stat.totalBytes / (1024L * 1024L)
        } catch (_: Exception) {
            0L
        }
    }

    fun getStorageUsedMb(): Long {
        return try {
            val stat = StatFs(Environment.getDataDirectory().path)
            (stat.totalBytes - stat.availableBytes) / (1024L * 1024L)
        } catch (_: Exception) {
            0L
        }
    }

    fun getMemoryTotalMb(context: Context): Long {
        return try {
            val am = context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager
            val mi = ActivityManager.MemoryInfo()
            am.getMemoryInfo(mi)
            mi.totalMem / (1024L * 1024L)
        } catch (_: Exception) {
            0L
        }
    }

    fun getMemoryUsedMb(context: Context): Long {
        return try {
            val am = context.getSystemService(Context.ACTIVITY_SERVICE) as ActivityManager
            val mi = ActivityManager.MemoryInfo()
            am.getMemoryInfo(mi)
            (mi.totalMem - mi.availMem) / (1024L * 1024L)
        } catch (_: Exception) {
            0L
        }
    }
}
