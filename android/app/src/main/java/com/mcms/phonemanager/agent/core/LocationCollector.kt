package com.mcms.phonemanager.agent.core

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.location.Location
import android.location.LocationListener
import android.location.LocationManager
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.resume

/**
 * Low-power approximate location reader + on-demand precise GPS/Network location collector.
 * Zero AndroidX dependencies (uses native `Context.checkSelfPermission`).
 */
object LocationCollector {

    data class LocationData(
        val latitude: Double,
        val longitude: Double,
        val accuracy: Float,
        val provider: String,
        val timeMs: Long
    )

    private fun hasAnyLocationPermission(context: Context): Boolean {
        return context.checkSelfPermission(Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED ||
            context.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED
    }

    private fun hasFineLocationPermission(context: Context): Boolean {
        return context.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED
    }

    private fun Location.toData() = LocationData(
        latitude = latitude,
        longitude = longitude,
        accuracy = accuracy,
        provider = provider ?: "unknown",
        timeMs = time
    )

    fun getApproximateLocation(context: Context): LocationData? {
        if (!hasAnyLocationPermission(context)) return null
        return try {
            val lm = context.getSystemService(Context.LOCATION_SERVICE) as LocationManager
            val providers = arrayOf(
                LocationManager.NETWORK_PROVIDER,
                LocationManager.GPS_PROVIDER,
                LocationManager.PASSIVE_PROVIDER
            )
            var best: Location? = null
            for (p in providers) {
                if (!lm.isProviderEnabled(p)) continue
                try {
                    @Suppress("MissingPermission")
                    val loc = lm.getLastKnownLocation(p) ?: continue
                    if (best == null || loc.time > best.time + 60_000L || loc.accuracy < best.accuracy) {
                        best = loc
                    }
                } catch (_: SecurityException) {
                }
            }
            best?.toData()
        } catch (e: Exception) {
            RingLogBuffer.w("Location", "Approximate location failed: ${e.message}")
            null
        }
    }

    suspend fun getPreciseLocation(context: Context, timeoutMs: Long = 25_000L): LocationData? {
        if (!hasFineLocationPermission(context)) {
            RingLogBuffer.w("Location", "Missing ACCESS_FINE_LOCATION permission")
            return getApproximateLocation(context)
        }
        val lm = context.getSystemService(Context.LOCATION_SERVICE) as LocationManager
        val gpsOn = try { lm.isProviderEnabled(LocationManager.GPS_PROVIDER) } catch (_: Exception) { false }
        val netOn = try { lm.isProviderEnabled(LocationManager.NETWORK_PROVIDER) } catch (_: Exception) { false }
        if (!gpsOn && !netOn) {
            RingLogBuffer.w("Location", "GPS and Network location providers are disabled")
            return null
        }

        val result = withTimeoutOrNull(timeoutMs) {
            suspendCancellableCoroutine<LocationData?> { cont ->
                val mainHandler = Handler(Looper.getMainLooper())
                val resumed = AtomicBoolean(false)
                lateinit var listener: LocationListener
                listener = object : LocationListener {
                    override fun onLocationChanged(location: Location) {
                        if (resumed.compareAndSet(false, true)) {
                            try { lm.removeUpdates(listener) } catch (_: Exception) {}
                            if (cont.isActive) cont.resume(location.toData())
                        }
                    }
                    override fun onProviderEnabled(provider: String) {}
                    override fun onProviderDisabled(provider: String) {}
                    @Deprecated("Deprecated in Java")
                    override fun onStatusChanged(provider: String?, status: Int, extras: Bundle?) {}
                }

                try {
                    @Suppress("MissingPermission")
                    if (gpsOn) {
                        lm.requestLocationUpdates(
                            LocationManager.GPS_PROVIDER, 0L, 0f, listener, Looper.getMainLooper()
                        )
                    }
                    @Suppress("MissingPermission")
                    if (netOn) {
                        lm.requestLocationUpdates(
                            LocationManager.NETWORK_PROVIDER, 0L, 0f, listener, Looper.getMainLooper()
                        )
                    }
                } catch (e: Exception) {
                    RingLogBuffer.e("Location", "requestLocationUpdates error: ${e.message}")
                    if (resumed.compareAndSet(false, true) && cont.isActive) cont.resume(null)
                }

                cont.invokeOnCancellation {
                    mainHandler.post { try { lm.removeUpdates(listener) } catch (_: Exception) {} }
                }
            }
        }
        return result ?: getApproximateLocation(context)
    }
}
