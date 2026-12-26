package com.mcms.phonemanager.agent.core

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context

/**
 * Layer 3 Keep-Alive: Native Android [JobService] replacing heavy `WorkManager` (+ Room DB).
 *
 * Schedules:
 * - Periodic 15-minute watchdog ensuring [CoreManageService] is running.
 * - One-shot network-recovery trigger when connectivity comes back online.
 */
class KeepAliveJobService : JobService() {

    companion object {
        private const val JOB_ID_PERIODIC = 20001
        private const val JOB_ID_NETWORK = 20002
        private const val PERIODIC_INTERVAL_MS = 15L * 60_000L

        fun scheduleAll(context: Context) {
            val appCtx = context.applicationContext
            val scheduler = appCtx.getSystemService(Context.JOB_SCHEDULER_SERVICE) as? JobScheduler
                ?: return
            val component = ComponentName(appCtx, KeepAliveJobService::class.java)

            try {
                val periodic = JobInfo.Builder(JOB_ID_PERIODIC, component)
                    .setPeriodic(PERIODIC_INTERVAL_MS)
                    .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                    .setPersisted(true)
                    .build()
                scheduler.schedule(periodic)
            } catch (_: Exception) {
            }

            try {
                val netTrigger = JobInfo.Builder(JOB_ID_NETWORK, component)
                    .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                    .setMinimumLatency(30_000L)
                    .setOverrideDeadline(15L * 60_000L)
                    .build()
                scheduler.schedule(netTrigger)
            } catch (_: Exception) {
            }
        }
    }

    override fun onStartJob(params: JobParameters?): Boolean {
        try {
            if (AgentConfig.getServerUrl(this).isNotBlank()) {
                CoreManageService.start(this)
            }
        } catch (_: Exception) {
        }
        jobFinished(params, false)
        return false
    }

    override fun onStopJob(params: JobParameters?): Boolean = false
}
