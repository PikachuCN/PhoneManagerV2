package com.mcms.phonemanager.agent

import android.app.Application
import com.mcms.phonemanager.agent.core.AgentConfig
import com.mcms.phonemanager.agent.core.KeepAliveJobService
import com.mcms.phonemanager.agent.core.WakeupAlarmReceiver
import okhttp3.ConnectionPool
import okhttp3.OkHttpClient
import java.util.concurrent.TimeUnit

/**
 * Ultra-minimal Application class holding the single shared [OkHttpClient] instance
 * used across HTTP enrollment/OTA/apps API and the derived WebSocket tunnel client
 * (sharing the exact same [ConnectionPool] and [okhttp3.Dispatcher]).
 *
 * NEVER stores Activity references!
 */
class AgentApp : Application() {

    companion object {
        const val WS_PING_INTERVAL_SECONDS = 20L

        @Volatile
        private var sharedHttpClient: OkHttpClient? = null

        @Volatile
        private var sharedWsHttpClient: OkHttpClient? = null

        fun httpClient(): OkHttpClient {
            sharedHttpClient?.let { return it }
            return synchronized(this) {
                sharedHttpClient ?: OkHttpClient.Builder()
                    .connectTimeout(15, TimeUnit.SECONDS)
                    .readTimeout(0, TimeUnit.SECONDS) // Required for persistent WebSocket
                    .writeTimeout(30, TimeUnit.SECONDS)
                    .pingInterval(0, TimeUnit.SECONDS) // Base HTTP client (WS uses derived 20s ping client)
                    .connectionPool(ConnectionPool(4, 2, TimeUnit.MINUTES))
                    .retryOnConnectionFailure(true)
                    .build()
                    .also { sharedHttpClient = it }
            }
        }

        /**
         * Derived WebSocket [OkHttpClient] with 20-second transport-level WebSocket Ping/Pong
         * keepalive alongside Smux v2 `CMD_NOP`, sharing the base client's ConnectionPool & Dispatcher.
         */
        fun wsHttpClient(): OkHttpClient {
            sharedWsHttpClient?.let { return it }
            return synchronized(this) {
                sharedWsHttpClient ?: httpClient().newBuilder()
                    .pingInterval(WS_PING_INTERVAL_SECONDS, TimeUnit.SECONDS)
                    .build()
                    .also { sharedWsHttpClient = it }
            }
        }
    }

    override fun onCreate() {
        super.onCreate()
        // Idempotently load APK-embedded bootstrap config if present
        AgentConfig.applyBootstrapIfNeeded(this)
        // Register native JobScheduler & screen-aware Doze Alarm keep-alive hooks
        KeepAliveJobService.scheduleAll(this)
        WakeupAlarmReceiver.scheduleNext(this)
    }
}
