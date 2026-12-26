package com.mcms.phonemanager.agent.core

import android.content.Context
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraManager
import android.media.AudioAttributes
import android.media.AudioManager
import android.media.MediaPlayer
import android.media.RingtoneManager
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

/**
 * Find-My-Phone utility: plays max-volume alarm tone + blinks rear camera torch.
 */
object RingFinder {

    @Volatile private var player: MediaPlayer? = null
    @Volatile private var stopJob: Job? = null
    @Volatile private var torchJob: Job? = null

    fun ring(context: Context, durationSec: Int, scope: CoroutineScope) {
        stop()
        val dur = if (durationSec <= 0) 30 else durationSec.coerceAtMost(300)

        try {
            val am = context.getSystemService(Context.AUDIO_SERVICE) as AudioManager
            val maxVol = am.getStreamMaxVolume(AudioManager.STREAM_ALARM)
            am.setStreamVolume(AudioManager.STREAM_ALARM, maxVol, 0)

            val uri = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM)
                ?: RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE)

            if (uri != null) {
                player = MediaPlayer().apply {
                    setAudioAttributes(
                        AudioAttributes.Builder()
                            .setUsage(AudioAttributes.USAGE_ALARM)
                            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                            .build()
                    )
                    setDataSource(context, uri)
                    isLooping = true
                    setOnErrorListener { _, what, extra ->
                        RingLogBuffer.e("RingFinder", "MediaPlayer error what=$what extra=$extra")
                        stopAudio()
                        true
                    }
                    prepare()
                    start()
                }
            }
            RingLogBuffer.i("RingFinder", "Ring started (${dur}s)")
        } catch (e: Exception) {
            RingLogBuffer.w("RingFinder", "Audio ring error: ${e.message}")
            stopAudio()
        }

        startTorchBlink(context, scope)

        stopJob = scope.launch {
            delay(dur * 1000L)
            stop()
            RingLogBuffer.i("RingFinder", "Ring auto-stopped after ${dur}s")
        }
    }

    fun stop() {
        stopJob?.cancel()
        stopJob = null
        stopAudio()
        torchJob?.cancel()
        torchJob = null
    }

    private fun stopAudio() {
        try {
            player?.let {
                if (it.isPlaying) it.stop()
                it.release()
            }
        } catch (_: Exception) {
        }
        player = null
    }

    private fun startTorchBlink(context: Context, scope: CoroutineScope) {
        val cm = try {
            context.getSystemService(Context.CAMERA_SERVICE) as? CameraManager
        } catch (_: Exception) {
            null
        } ?: return

        val cameraId = findFlashCameraId(cm) ?: return
        torchJob = scope.launch {
            var on = false
            try {
                while (isActive) {
                    on = !on
                    try {
                        cm.setTorchMode(cameraId, on)
                    } catch (_: Exception) {
                    }
                    delay(500L)
                }
            } finally {
                try {
                    cm.setTorchMode(cameraId, false)
                } catch (_: Exception) {
                }
            }
        }
    }

    private fun findFlashCameraId(cm: CameraManager): String? {
        return try {
            cm.cameraIdList.firstOrNull { id ->
                val c = cm.getCameraCharacteristics(id)
                (c.get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true) &&
                    c.get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK
            } ?: cm.cameraIdList.firstOrNull { id ->
                cm.getCameraCharacteristics(id).get(CameraCharacteristics.FLASH_INFO_AVAILABLE) == true
            }
        } catch (_: Exception) {
            null
        }
    }
}
