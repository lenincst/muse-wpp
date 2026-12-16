package com.lecodaro.musewpp.service

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import com.lecodaro.musewpp.Prefs

/** Liga o servidor sozinho depois que o celular reinicia (antes e depois do desbloqueio) ou o app é atualizado. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        Log.i("BootReceiver", "evento ${intent.action}")
        if (!Prefs.enabled(context)) return
        WppService.start(context)
        WppService.scheduleWatchdog(context)
    }
}

/** Vigia periódico: se o serviço tiver sido morto pelo sistema, sobe de novo. */
class WatchdogReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (!Prefs.enabled(context)) return
        WppService.start(context)
    }
}
