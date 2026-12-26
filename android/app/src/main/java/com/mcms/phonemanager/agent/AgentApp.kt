package com.mcms.phonemanager.agent

import android.app.Application
import com.mcms.phonemanager.agent.core.KeepAliveJobService
import com.mcms.phonemanager.agent.core.WakeupAlarmReceiver
import okhttp3.ConnectionPool
import okhttp3.OkHttpClient
import java.util.concurrent.TimeUnit

/**
 * Ultra-minimal Application class holding ONLY the single shared [OkHttpClient] instance
 * used across HTTP enrollment/OTA/apps API and the Smux v2 WebSocket tunnel.
 *
 * NEVER stores Activity references!
 */
class AgentApp : Application() {

    companion object {
        @Volatile
        private var sharedHttpClient: OkHttpClient? = null

        fun httpClient(): OkHttpClient {
            sharedHttpClient?.let { return it }
            return synchronized(this) {
                sharedHttpClient ?: OkHttpClient.Builder()
                    .connectTimeout(15, TimeUnit.SECONDS)
                    .readTimeout(0, TimeUnit.SECONDS) // Required for persistent WebSocket
                    .writeTimeout(30, TimeUnit.SECONDS)
                    .pingInterval(0, TimeUnit.SECONDS) // Smux v2 handles keepalive via CMD_NOP
                    .connectionPool(ConnectionPool(4, 2, TimeUnit.MINUTES))
                    .retryOnConnectionFailure(true)
                    .build()
                    .also { sharedHttpClient = it }
            }
        }
    }

    override fun onCreate() {
        super.onCreate()
        // Register native JobScheduler & Doze Alarm keep-alive hooks
        KeepAliveJobService.scheduleAll(this)
        WakeupAlarmReceiver.scheduleNext(this)
    }
}
