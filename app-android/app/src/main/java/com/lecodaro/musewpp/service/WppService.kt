package com.lecodaro.musewpp.service

import android.app.AlarmManager
import android.app.Notification
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.wifi.WifiManager
import android.os.Build
import android.os.IBinder
import android.os.PowerManager
import android.os.SystemClock
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.lecodaro.musewpp.MuseWppApp
import com.lecodaro.musewpp.Prefs
import com.lecodaro.musewpp.R
import com.lecodaro.musewpp.core.Core
import com.lecodaro.musewpp.core.CoreStatus
import com.lecodaro.musewpp.ui.MainActivity
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

/**
 * Serviço em primeiro plano que mantém o servidor (núcleo Go) ligado o tempo todo.
 * START_STICKY + vigia por alarme + receptor de boot garantem que ele volte sozinho.
 */
class WppService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var netCallback: ConnectivityManager.NetworkCallback? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        goForeground(CoreStatus())
        acquireLocks()
        watchNetwork()
        scope.launch {
            Core.status
                .map { Triple(it.connectedCount, it.relay, it.accounts.size) }
                .distinctUntilChanged()
                .collect { goForeground(Core.status.value) }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        goForeground(Core.status.value)
        scope.launch {
            try {
                Core.start(applicationContext)
            } catch (e: Exception) {
                Log.e(TAG, "falha ao iniciar o núcleo", e)
            }
        }
        scheduleWatchdog(this)
        return START_STICKY
    }

    override fun onDestroy() {
        netCallback?.let { getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(it) }
        wakeLock?.takeIf { it.isHeld }?.release()
        wifiLock?.takeIf { it.isHeld }?.release()
        scope.cancel()
        // Só desligamos o núcleo se a pessoa desativou o app; senão o vigia religa.
        if (!Prefs.enabled(this)) Core.stop()
        super.onDestroy()
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        // Usuário arrastou o app da lista de recentes: garante a volta.
        if (Prefs.enabled(this)) scheduleWatchdog(this, soon = true)
        super.onTaskRemoved(rootIntent)
    }

    private fun goForeground(s: CoreStatus) {
        val total = s.accounts.size
        val on = s.connectedCount
        val text = when {
            !s.server -> "Iniciando…"
            total == 0 -> "Falta conectar um número de WhatsApp"
            on == 0 -> "Reconectando ao WhatsApp…"
            !s.relay -> "Sem ligação com o Muse · tentando de novo"
            on < total -> "$on de $total números conectados · Muse pode acessar"
            total == 1 -> "WhatsApp conectado · Muse pode acessar"
            else -> "$total números conectados · Muse pode acessar"
        }
        val open = PendingIntent.getActivity(
            this, 0, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val n: Notification = NotificationCompat.Builder(this, MuseWppApp.CHANNEL_SERVICE)
            .setSmallIcon(R.drawable.ic_stat_musewpp)
            .setContentTitle("Muse WPP ativo")
            .setContentText(text)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setContentIntent(open)
            .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
            .build()
        val type = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0
        ServiceCompat.startForeground(this, NOTIFICATION_ID, n, type)
    }

    private fun acquireLocks() {
        val pm = getSystemService(PowerManager::class.java)
        wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "MuseWPP::servidor").apply {
            setReferenceCounted(false)
            acquire()
        }
        try {
            val wm = applicationContext.getSystemService(WifiManager::class.java)
            val mode = if (Build.VERSION.SDK_INT >= 29) WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            else @Suppress("DEPRECATION") WifiManager.WIFI_MODE_FULL_HIGH_PERF
            wifiLock = wm.createWifiLock(mode, "MuseWPP::wifi").apply {
                setReferenceCounted(false)
                acquire()
            }
        } catch (e: Exception) {
            Log.w(TAG, "sem wifi lock", e)
        }
    }

    /** Quando a rede muda (Wi-Fi ↔ dados, ou volta), reconecta na hora em vez de esperar o backoff. */
    private fun watchNetwork() {
        val cm = getSystemService(ConnectivityManager::class.java)
        val cb = object : ConnectivityManager.NetworkCallback() {
            private var first = true
            override fun onAvailable(network: Network) {
                if (first) { first = false; return }
                if (Core.isRunning()) Core.reconnect()
            }

            override fun onLost(network: Network) {
                first = false
            }
        }
        cm.registerDefaultNetworkCallback(cb)
        netCallback = cb
    }

    companion object {
        private const val TAG = "WppService"
        private const val NOTIFICATION_ID = 1

        /** Inicia o serviço; devolve false se o Android não deixou (app em segundo plano sem exceção de bateria). */
        fun start(context: Context): Boolean = try {
            ContextCompat.startForegroundService(context, Intent(context, WppService::class.java))
            true
        } catch (e: Exception) {
            Log.w(TAG, "não foi possível iniciar agora: ${e.message}")
            false
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, WppService::class.java))
        }

        fun scheduleWatchdog(context: Context, soon: Boolean = false) {
            val am = context.getSystemService(AlarmManager::class.java)
            val pi = PendingIntent.getBroadcast(
                context, 0, Intent(context, WatchdogReceiver::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
            )
            val first = SystemClock.elapsedRealtime() + if (soon) 60_000L else AlarmManager.INTERVAL_FIFTEEN_MINUTES
            am.setInexactRepeating(AlarmManager.ELAPSED_REALTIME_WAKEUP, first, AlarmManager.INTERVAL_FIFTEEN_MINUTES, pi)
        }
    }
}
