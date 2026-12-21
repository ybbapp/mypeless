package dev.mygo

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.hardware.Sensor
import android.hardware.SensorEvent
import android.hardware.SensorEventListener
import android.hardware.SensorManager
import android.os.Build
import android.os.PowerManager
import org.json.JSONObject
import kotlin.math.abs
import kotlin.math.sqrt

class KeepAliveService : Service() {
    private var wake: PowerManager.WakeLock? = null

    override fun onBind(intent: Intent?) = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        try {
            val channel = "remote-connection"
            requireNotNull(getSystemService(NotificationManager::class.java)).createNotificationChannel(
                NotificationChannel(channel, "远程连接", NotificationManager.IMPORTANCE_LOW)
            )
            val builder = Notification.Builder(this, channel)
                .setSmallIcon(android.R.drawable.stat_sys_upload_done)
                .setContentTitle("Mypeless 已保持连接")
                .setOngoing(true)
                .setOnlyAlertOnce(true)
            packageManager.getLaunchIntentForPackage(packageName)?.let {
                builder.setContentIntent(PendingIntent.getActivity(this, 0, it, PendingIntent.FLAG_IMMUTABLE))
            }
            val notification = builder.build()
            var mic = intent?.getBooleanExtra("mic", false) == true &&
                checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
            if (Build.VERSION.SDK_INT >= 29) {
                val connected = ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE
                if (mic && Build.VERSION.SDK_INT >= 30) {
                    try {
                        startForeground(201, notification, connected or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE)
                    } catch (_: SecurityException) {
                        mic = false
                        startForeground(201, notification, connected)
                    }
                } else startForeground(201, notification, connected)
            } else startForeground(201, notification)
            if (wake == null) {
                wake = requireNotNull(getSystemService(PowerManager::class.java))
                    .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "Mypeless:Remote")
                wake?.acquire()
            }
            HandsetSensors.serviceReady(mic)
        } catch (_: RuntimeException) {
            HandsetSensors.serviceReady(false)
            PluginHost.emit("remoteinput", "powerError")
            stopSelf()
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        HandsetSensors.serviceReady(false)
        wake?.let { if (it.isHeld) it.release() }
        wake = null
        super.onDestroy()
    }
}

// Service, plugin calls and sensor callbacks all run on the main looper.
internal class HandsetSensors private constructor(
    private val epoch: Int,
    private val practice: Boolean,
) : SensorEventListener {
    companion object {
        private var foregroundMic = false
        private var capturing = false
        private var ready = false
        private var current: HandsetSensors? = null

        fun serviceReady(value: Boolean) {
            foregroundMic = value
            reportReady()
        }

        fun captureReady(value: Boolean) {
            capturing = value
            reportReady()
        }

        private fun reportReady() {
            val active = foregroundMic && capturing
            if (active != ready) {
                ready = active
                PluginHost.emit("remoteinput", "keepAliveReady", JSONObject().put("ready", ready))
            }
            // Only stop sensors on keep-alive loss when the UI is actually in background.
            val activeSensors = current
            if (!ready && activeSensors != null && !activeSensors.practice && PluginHost.activity == null) {
                configure(0, false)
            }
        }

        fun configure(epoch: Int, practice: Boolean) {
            current?.close()
            current = null
            if (epoch == 0) return
            if (!practice && !ready && PluginHost.activity == null) return
            val sensors = HandsetSensors(epoch, practice)
            current = sensors
            val available = runCatching { sensors.start() }.getOrDefault(false)
            if (!available) {
                sensors.close()
                current = null
            }
            sensors.emit(
                "proximityAvailable",
                JSONObject()
                    .put("available", available)
                    .put("proximityAvailable", sensors.proximityAvailable)
                    .put("raiseAvailable", sensors.raiseAvailable)
                    .put("screenOff", sensors.screenLock?.isHeld == true)
            )
        }
    }

    private val manager = PluginHost.context.getSystemService(SensorManager::class.java)
    private var screenLock: PowerManager.WakeLock? = null
    private var proximityAvailable = false
    private var raiseAvailable = false
    private var posture = ""
    private val gravity = FloatArray(3)
    private var gravityInit = false

    private fun emit(name: String, data: JSONObject) {
        PluginHost.emit("remoteinput", name, data.put("epoch", epoch))
    }

    private fun start(): Boolean {
        val sensors = manager ?: return false
        val proximity = sensors.getDefaultSensor(Sensor.TYPE_PROXIMITY, true)
            ?: sensors.getDefaultSensor(Sensor.TYPE_PROXIMITY, false)
        if (proximity != null && proximity.maximumRange > 0 &&
            sensors.registerListener(this, proximity, SensorManager.SENSOR_DELAY_NORMAL)
        ) {
            proximityAvailable = true
            runCatching {
                val power = PluginHost.context.getSystemService(PowerManager::class.java)
                val level = PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK
                if (power?.isWakeLockLevelSupported(level) == true) {
                    screenLock = power.newWakeLock(level, "Mypeless:Handset")
                    screenLock?.acquire()
                }
            }
        }
        val acceleration = sensors.getDefaultSensor(Sensor.TYPE_ACCELEROMETER)
        if (acceleration != null && sensors.registerListener(this, acceleration, 50_000)) {
            raiseAvailable = true
        } else if (proximityAvailable) {
            reportPosture("upright")
        }
        return proximityAvailable || raiseAvailable
    }

    private fun close() {
        manager?.unregisterListener(this)
        screenLock?.let { if (it.isHeld) it.release() }
        screenLock = null
    }

    private fun reportPosture(value: String) {
        if (posture == value) return
        posture = value
        emit("posture", JSONObject().put("posture", value))
    }

    override fun onAccuracyChanged(sensor: Sensor?, accuracy: Int) = Unit

    override fun onSensorChanged(event: SensorEvent) {
        if (current !== this) return
        when (event.sensor.type) {
            Sensor.TYPE_PROXIMITY -> {
                val near = event.values[0] < minOf(5f, event.sensor.maximumRange)
                emit("proximity", JSONObject().put("near", near))
            }
            Sensor.TYPE_ACCELEROMETER -> {
                if (!gravityInit) {
                    gravity[0] = event.values[0]
                    gravity[1] = event.values[1]
                    gravity[2] = event.values[2]
                    gravityInit = true
                } else {
                    val alpha = 0.65f
                    gravity[0] = alpha * gravity[0] + (1f - alpha) * event.values[0]
                    gravity[1] = alpha * gravity[1] + (1f - alpha) * event.values[1]
                    gravity[2] = alpha * gravity[2] + (1f - alpha) * event.values[2]
                }
                val norm = sqrt(gravity[0] * gravity[0] + gravity[1] * gravity[1] + gravity[2] * gravity[2])
                if (norm < 1f) return
                val gx = gravity[0] / norm
                val gy = gravity[1] / norm
                val gz = gravity[2] / norm
                // Android accelerometer measures upward reaction force:
                //   faceDown   : screen faces ground / desk        -> gz < -0.80
                //   upsideDown : top edge faces ground / pocket    -> gy < -0.68
                //   flat       : desk or resting in hand (0°–44°)  -> gz > 0.70 && gy < 0.70
                //   raised     : held up to mouth/chin (48°–118°)  -> gy >= 0.74, gz in [-0.48, 0.70], |gx| <= 0.62
                //                with hysteresis (down to ~38°) while already raised
                //   upright    : other upright angles
                reportPosture(
                    when {
                        gz < -0.80f -> "faceDown"
                        gy < -0.68f -> "upsideDown"
                        posture == "raised" -> when {
                            gy >= 0.61f && gz in -0.56f..0.80f && abs(gx) <= 0.70f -> "raised"
                            gz > 0.75f && gy < 0.62f -> "flat"
                            else -> "upright"
                        }
                        gz > 0.70f && gy < 0.70f -> "flat"
                        gy >= 0.74f && gz in -0.48f..0.70f && abs(gx) <= 0.62f -> "raised"
                        else -> "upright"
                    }
                )
            }
        }
    }
}
