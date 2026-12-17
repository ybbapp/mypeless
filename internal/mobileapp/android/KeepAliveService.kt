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
internal class HandsetSensors private constructor(private val epoch: Int) : SensorEventListener {
    companion object {
        private var foregroundMic = false
        private var capturing = false
        private var ready = false
        private var current: HandsetSensors? = null

        fun serviceReady(value: Boolean) {
            foregroundMic = value
            if (!value) configure(0, false)
            reportReady()
        }

        fun captureReady(value: Boolean) {
            capturing = value
            reportReady()
        }

        private fun reportReady() {
            val active = foregroundMic && capturing
            if (active == ready) return
            ready = active
            if (!ready) configure(0, false)
            PluginHost.emit("remoteinput", "keepAliveReady", JSONObject().put("ready", ready))
        }

        fun configure(epoch: Int, practice: Boolean) {
            current?.close()
            current = null
            if (epoch == 0 || (!ready && !practice)) return
            val sensors = HandsetSensors(epoch)
            current = sensors
            val available = runCatching { sensors.start() }.getOrDefault(false)
            if (!available) sensors.close()
            sensors.emit("proximityAvailable", JSONObject().put("available", available)
                .put("screenOff", sensors.screenLock?.isHeld == true))
        }
    }

    private val manager = PluginHost.context.getSystemService(SensorManager::class.java)
    private var screenLock: PowerManager.WakeLock? = null
    private var posture = ""

    private fun emit(name: String, data: JSONObject) {
        PluginHost.emit("remoteinput", name, data.put("epoch", epoch))
    }

    private fun start(): Boolean {
        val sensors = manager ?: return false
        val proximity = sensors.getDefaultSensor(Sensor.TYPE_PROXIMITY, true)
            ?: sensors.getDefaultSensor(Sensor.TYPE_PROXIMITY, false) ?: return false
        if (proximity.maximumRange <= 0 || !sensors.registerListener(this, proximity, SensorManager.SENSOR_DELAY_NORMAL)) return false
        val acceleration = sensors.getDefaultSensor(Sensor.TYPE_ACCELEROMETER)
        if (acceleration == null || !sensors.registerListener(this, acceleration, 200_000)) {
            reportPosture("upright")
        }
        runCatching {
            val power = PluginHost.context.getSystemService(PowerManager::class.java)
            val level = PowerManager.PROXIMITY_SCREEN_OFF_WAKE_LOCK
            if (power?.isWakeLockLevelSupported(level) == true) {
                screenLock = power.newWakeLock(level, "Mypeless:Handset")
                screenLock?.acquire()
            }
        }
        return true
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
            Sensor.TYPE_ACCELEROMETER -> reportPosture(when {
                event.values[2] < -0.85f * SensorManager.GRAVITY_EARTH -> "faceDown"
                event.values[1] < -0.75f * SensorManager.GRAVITY_EARTH -> "upsideDown"
                else -> "upright"
            })
        }
    }
}
