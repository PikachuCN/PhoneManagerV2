package com.mcms.phonemanager.agent.core

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager

/**
 * Coordinates screen-off / Doze hardware keep-alive locks, broadcast listeners, and
 * adaptive zero-amplitude silent [AudioTrack] anti-freeze protection.
 *
 * Root cause addressed:
 * Without holding [PowerManager.PARTIAL_WAKE_LOCK] and [WifiManager.WifiLock], modern Android
 * devices suspend CPU timers and Wi-Fi radios shortly after screen-off, freezing coroutine-based
 * Smux `CMD_NOP` keepalives and getting evicted by the server's 75s idle timeout.
 *
 * Remote configuration (`keepalive.mode`):
 * - `smart` (default): holds WakeLock + WifiLock while enrolled; additionally attaches an
 *   ultra-small 0-volume silent [AudioTrack] ONLY when the screen is off AND (charging OR
 *   running on aggressive OEM ROMs: Xiaomi/Redmi/POCO/OPPO/Realme/OnePlus/vivo/iQOO/Huawei/Honor/Meizu),
 *   releasing it immediately when the screen turns back on.
 * - `aggressive`: holds WakeLock + WifiLock + silent [AudioTrack] 24/7 while enrolled.
 * - `standard`: holds WakeLock + WifiLock while enrolled without silent [AudioTrack]
 *   (unless legacy remote key `keepalive.silentAudio=true` is explicitly enabled).
 */
class ScreenKeepAliveCoordinator(
    context: Context,
    private val onScreenOrIdleWakeup: (reason: String) -> Unit,
    private val onScreenStateChanged: (screenInteractive: Boolean) -> Unit = {}
) {
    companion object {
        const val KEY_KEEPALIVE_MODE = "keepalive.mode"
        const val KEY_TUNNEL_CELLULAR_FAILOVER = "keepalive.tunnelCellularFailover"

        const val MODE_SMART = "smart"
        const val MODE_AGGRESSIVE = "aggressive"
        const val MODE_STANDARD = "standard"

        private val AGGRESSIVE_OEM_BRANDS = setOf(
            "xiaomi", "redmi", "poco",
            "oppo", "realme", "oneplus",
            "vivo", "iqoo",
            "huawei", "honor",
            "meizu"
        )

        fun normalizeMode(raw: String?): String = when (raw?.trim()?.lowercase()) {
            MODE_AGGRESSIVE -> MODE_AGGRESSIVE
            MODE_STANDARD -> MODE_STANDARD
            MODE_SMART -> MODE_SMART
            else -> MODE_SMART
        }

        fun isAggressiveOem(
            manufacturer: String? = Build.MANUFACTURER,
            brand: String? = Build.BRAND
        ): Boolean {
            val m = manufacturer?.trim()?.lowercase().orEmpty()
            val b = brand?.trim()?.lowercase().orEmpty()
            return AGGRESSIVE_OEM_BRANDS.any { oem ->
                m == oem || b == oem || m.contains(oem) || b.contains(oem)
            }
        }

        fun shouldRunSilentAudio(
            mode: String,
            legacySilentAudio: Boolean,
            screenInteractive: Boolean,
            charging: Boolean,
            aggressiveOem: Boolean,
            enrolled: Boolean
        ): Boolean {
            if (!enrolled) return false
            if (legacySilentAudio) return true
            return when (normalizeMode(mode)) {
                MODE_AGGRESSIVE -> true
                MODE_SMART -> !screenInteractive && (charging || aggressiveOem)
                MODE_STANDARD -> false
                else -> !screenInteractive && (charging || aggressiveOem)
            }
        }
    }

    private val appContext = context.applicationContext
    private val lock = Any()

    @Volatile private var started = false
    @Volatile private var screenInteractive = true

    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var silentAudioTrack: AudioTrack? = null
    private var systemReceiver: BroadcastReceiver? = null

    fun start() {
        synchronized(lock) {
            if (started) {
                syncPolicyLocked()
                return
            }
            started = true
            screenInteractive = queryScreenInteractive()
            registerReceiversLocked()
            syncPolicyLocked()
        }
        WakeupAlarmReceiver.scheduleForScreenState(appContext, screenInteractive)
    }

    fun stop() {
        synchronized(lock) {
            if (!started) return
            started = false
            unregisterReceiversLocked()
            stopSilentAudioLocked()
            releaseHardwareLocksLocked()
        }
    }

    /** Re-evaluates WakeLock, WifiLock, and silent AudioTrack against current enrollment & remote config. */
    fun syncPolicy() {
        synchronized(lock) {
            if (!started) return
            screenInteractive = queryScreenInteractive()
            syncPolicyLocked()
        }
    }

    fun currentMode(): String = AgentConfig.getKeepAliveMode(appContext)
    fun isScreenInteractive(): Boolean = screenInteractive
    fun isSilentAudioActive(): Boolean = synchronized(lock) { silentAudioTrack != null }
    fun isWakeLockHeld(): Boolean = synchronized(lock) { wakeLock?.isHeld == true }
    fun isWifiLockHeld(): Boolean = synchronized(lock) { wifiLock?.isHeld == true }

    private fun syncPolicyLocked() {
        val enrolled = AgentConfig.isEnrolled(appContext)
        if (!enrolled) {
            stopSilentAudioLocked()
            releaseHardwareLocksLocked()
            return
        }

        acquireHardwareLocksLocked()

        val mode = AgentConfig.getKeepAliveMode(appContext)
        val legacySilent = AgentConfig.isSilentKeepAliveEnabled(appContext)
        val charging = try {
            DeviceInfoCollector.getBatteryExtras(appContext).isCharging
        } catch (_: Exception) {
            false
        }
        val shouldPlayAudio = shouldRunSilentAudio(
            mode = mode,
            legacySilentAudio = legacySilent,
            screenInteractive = screenInteractive,
            charging = charging,
            aggressiveOem = isAggressiveOem(),
            enrolled = true
        )
        if (shouldPlayAudio) {
            startSilentAudioLocked(mode)
        } else {
            stopSilentAudioLocked()
        }
    }

    @Suppress("DEPRECATION")
    private fun acquireHardwareLocksLocked() {
        try {
            if (wakeLock == null) {
                val pm = appContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
                wakeLock = pm?.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "pm2:tunnel_keepalive")?.apply {
                    setReferenceCounted(false)
                }
            }
            val wl = wakeLock
            if (wl != null && !wl.isHeld) {
                wl.acquire()
                RingLogBuffer.traceLocal("KeepAlive", "Acquired PARTIAL_WAKE_LOCK (pm2:tunnel_keepalive)")
            }
        } catch (e: Exception) {
            RingLogBuffer.w("KeepAlive", "Acquire PARTIAL_WAKE_LOCK failed: ${e.message}")
        }

        try {
            if (wifiLock == null) {
                val wm = appContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager
                val lockMode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                wifiLock = wm?.createWifiLock(lockMode, "pm2:wifi_keepalive")?.apply {
                    setReferenceCounted(false)
                }
            }
            val wfl = wifiLock
            if (wfl != null && !wfl.isHeld) {
                wfl.acquire()
                RingLogBuffer.traceLocal("KeepAlive", "Acquired WifiLock (pm2:wifi_keepalive)")
            }
        } catch (e: Exception) {
            RingLogBuffer.w("KeepAlive", "Acquire WifiLock failed: ${e.message}")
        }
    }

    private fun releaseHardwareLocksLocked() {
        wakeLock?.let { wl ->
            try {
                if (wl.isHeld) wl.release()
            } catch (_: Exception) {
            }
        }
        wakeLock = null

        wifiLock?.let { wfl ->
            try {
                if (wfl.isHeld) wfl.release()
            } catch (_: Exception) {
            }
        }
        wifiLock = null
    }

    private fun startSilentAudioLocked(mode: String) {
        if (silentAudioTrack != null) return
        try {
            val sampleRate = 8000
            val minBuf = AudioTrack.getMinBufferSize(
                sampleRate,
                AudioFormat.CHANNEL_OUT_MONO,
                AudioFormat.ENCODING_PCM_8BIT
            ).coerceAtLeast(1024)
            val silence = ByteArray(minBuf) { 128.toByte() } // 8-bit unsigned PCM zero-amplitude silence
            val track = AudioTrack.Builder()
                .setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_MEDIA)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build()
                )
                .setAudioFormat(
                    AudioFormat.Builder()
                        .setEncoding(AudioFormat.ENCODING_PCM_8BIT)
                        .setSampleRate(sampleRate)
                        .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
                        .build()
                )
                .setBufferSizeInBytes(silence.size)
                .setTransferMode(AudioTrack.MODE_STATIC)
                .build()
            track.write(silence, 0, silence.size)
            track.setLoopPoints(0, silence.size, -1)
            track.setVolume(0f)
            track.play()
            silentAudioTrack = track
            RingLogBuffer.i("KeepAlive", "Silent 0-volume keep-alive audio active (mode=$mode, screenOn=$screenInteractive)")
        } catch (e: Exception) {
            RingLogBuffer.w("KeepAlive", "Silent keep-alive audio skipped: ${e.message}")
        }
    }

    private fun stopSilentAudioLocked() {
        silentAudioTrack?.let { track ->
            try {
                track.stop()
                track.release()
                RingLogBuffer.traceLocal("KeepAlive", "Silent keep-alive audio released")
            } catch (_: Exception) {
            }
        }
        silentAudioTrack = null
    }

    private fun registerReceiversLocked() {
        if (systemReceiver != null) return
        val receiver = object : BroadcastReceiver() {
            override fun onReceive(ctx: Context, intent: Intent?) {
                val action = intent?.action ?: return
                handleSystemEvent(action)
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_USER_PRESENT)
            addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
            addAction(Intent.ACTION_POWER_CONNECTED)
            addAction(Intent.ACTION_POWER_DISCONNECTED)
        }
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                appContext.registerReceiver(receiver, filter, Context.RECEIVER_NOT_EXPORTED)
            } else {
                @Suppress("UnspecifiedRegisterReceiverFlag")
                appContext.registerReceiver(receiver, filter)
            }
            systemReceiver = receiver
        } catch (e: Exception) {
            RingLogBuffer.w("KeepAlive", "Register screen/doze receiver failed: ${e.message}")
        }
    }

    private fun unregisterReceiversLocked() {
        systemReceiver?.let {
            try {
                appContext.unregisterReceiver(it)
            } catch (_: Exception) {
            }
        }
        systemReceiver = null
    }

    private fun handleSystemEvent(action: String) {
        var wakeupReason: String? = null
        var notifyScreenState: Boolean? = null

        synchronized(lock) {
            if (!started) return
            when (action) {
                Intent.ACTION_SCREEN_OFF -> {
                    screenInteractive = false
                    notifyScreenState = false
                    syncPolicyLocked()
                    wakeupReason = "screen_off"
                }
                Intent.ACTION_SCREEN_ON -> {
                    screenInteractive = true
                    notifyScreenState = true
                    syncPolicyLocked()
                    wakeupReason = "screen_on"
                }
                Intent.ACTION_USER_PRESENT -> {
                    screenInteractive = true
                    notifyScreenState = true
                    syncPolicyLocked()
                    wakeupReason = "user_present"
                }
                PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED -> {
                    val pm = appContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
                    val idle = try {
                        pm?.isDeviceIdleMode == true
                    } catch (_: Exception) {
                        false
                    }
                    syncPolicyLocked()
                    wakeupReason = if (idle) "doze_enter" else "doze_exit"
                }
                Intent.ACTION_POWER_CONNECTED, Intent.ACTION_POWER_DISCONNECTED -> {
                    syncPolicyLocked()
                }
            }
        }

        notifyScreenState?.let { isOn ->
            WakeupAlarmReceiver.scheduleForScreenState(appContext, isOn)
            try {
                onScreenStateChanged(isOn)
            } catch (_: Exception) {
            }
        }

        wakeupReason?.let { reason ->
            RingLogBuffer.traceLocal("KeepAlive", "System event=$action -> verify tunnel ($reason)")
            try {
                onScreenOrIdleWakeup(reason)
            } catch (_: Exception) {
            }
        }
    }

    private fun queryScreenInteractive(): Boolean {
        return try {
            val pm = appContext.getSystemService(Context.POWER_SERVICE) as? PowerManager
            pm?.isInteractive ?: true
        } catch (_: Exception) {
            true
        }
    }
}
