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
import android.os.Build
import android.os.PowerManager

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
            if (Build.VERSION.SDK_INT >= 29) {
                val connected = ServiceInfo.FOREGROUND_SERVICE_TYPE_CONNECTED_DEVICE
                val recording = Build.VERSION.SDK_INT >= 30 && intent?.getBooleanExtra("mic", false) == true &&
                    checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
                if (recording) {
                    try {
                        startForeground(201, notification, connected or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE)
                    } catch (_: SecurityException) {
                        startForeground(201, notification, connected)
                    }
                } else startForeground(201, notification, connected)
            } else startForeground(201, notification)
            if (wake == null) {
                wake = requireNotNull(getSystemService(PowerManager::class.java))
                    .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "Mypeless:Remote")
                wake?.acquire()
            }
        } catch (_: RuntimeException) {
            PluginHost.emit("remoteinput", "powerError")
            stopSelf()
        }
        return START_NOT_STICKY
    }

    override fun onDestroy() {
        wake?.let { if (it.isHeld) it.release() }
        wake = null
        super.onDestroy()
    }
}
