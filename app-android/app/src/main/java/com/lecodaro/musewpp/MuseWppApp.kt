package com.lecodaro.musewpp

import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context

class MuseWppApp : Application() {
    override fun onCreate() {
        super.onCreate()
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL_SERVICE, "Servidor ligado", NotificationManager.IMPORTANCE_LOW).apply {
                description = "Aviso fixo enquanto o Muse WPP está funcionando"
                setShowBadge(false)
            }
        )
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL_ALERTS, "Avisos", NotificationManager.IMPORTANCE_DEFAULT).apply {
                description = "Quando o WhatsApp desconecta ou há atualização"
            }
        )
    }

    companion object {
        const val CHANNEL_SERVICE = "servidor"
        const val CHANNEL_ALERTS = "avisos"
    }
}

/**
 * Tudo fica no armazenamento "protegido pelo aparelho", que já está disponível
 * logo depois de ligar o celular, antes do primeiro desbloqueio. Assim o servidor
 * volta sozinho mesmo que ninguém desbloqueie a tela.
 */
fun Context.safeStorage(): Context =
    if (isDeviceProtectedStorage) this else createDeviceProtectedStorageContext()

object Prefs {
    private fun sp(c: Context) = c.safeStorage().getSharedPreferences("musewpp", Context.MODE_PRIVATE)

    fun enabled(c: Context) = sp(c).getBoolean("enabled", false)
    fun setEnabled(c: Context, v: Boolean) = sp(c).edit().putBoolean("enabled", v).apply()

    fun setupDone(c: Context) = sp(c).getBoolean("setup_done", false)
    fun setSetupDone(c: Context, v: Boolean) = sp(c).edit().putBoolean("setup_done", v).apply()

    fun phone(c: Context) = sp(c).getString("phone", "+55") ?: "+55"
    fun setPhone(c: Context, v: String) = sp(c).edit().putString("phone", v).apply()
}
