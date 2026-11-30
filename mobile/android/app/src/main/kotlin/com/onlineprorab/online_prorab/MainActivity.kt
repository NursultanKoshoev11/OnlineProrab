package com.onlineprorab.online_prorab

import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.os.Build
import android.os.Bundle
import io.flutter.embedding.android.FlutterActivity

class MainActivity : FlutterActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        createProjectNotificationChannel()
    }

    /**
     * Creates the channel named in AndroidManifest as Firebase's default.
     *
     * From Android 8 on, a notification without an existing channel is never
     * shown; without a channel of our own, Firebase files every push under a
     * generic "Miscellaneous" heading, which is what the user sees in the
     * system notification settings. Creating it is idempotent, so running it
     * on every start is safe, and the name the user reads stays ours.
     */
    private fun createProjectNotificationChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val channel = NotificationChannel(
            PROJECT_NOTIFICATION_CHANNEL_ID,
            getString(R.string.project_notification_channel_name),
            NotificationManager.IMPORTANCE_DEFAULT,
        )
        channel.description =
            getString(R.string.project_notification_channel_description)
        val manager =
            getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager
        manager?.createNotificationChannel(channel)
    }

    private companion object {
        // Must match com.google.firebase.messaging.default_notification_channel_id.
        const val PROJECT_NOTIFICATION_CHANNEL_ID = "stroy_project_updates"
    }
}
