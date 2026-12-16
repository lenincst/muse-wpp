package com.lecodaro.musewpp.ui

import android.Manifest
import android.annotation.SuppressLint
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.core.content.ContextCompat

/** Ajudas para o Android não matar o servidor. */
object KeepAlive {
    fun batteryOk(c: Context): Boolean =
        c.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(c.packageName)

    fun notificationsOk(c: Context): Boolean =
        Build.VERSION.SDK_INT < 33 ||
            ContextCompat.checkSelfPermission(c, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED

    /** As duas permissões obrigatórias. */
    fun requiredOk(c: Context): Boolean = notificationsOk(c) && batteryOk(c)

    @SuppressLint("BatteryLife") // é exatamente o caso de uso permitido: serviço que precisa ficar sempre ligado
    fun requestBattery(c: Context) {
        val i = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:${c.packageName}"))
        if (!tryStart(c, i)) openAppDetails(c)
    }

    /** Quando a pessoa já negou a notificação uma vez, o Android não pergunta de novo: abre a tela do app. */
    fun openNotificationSettings(c: Context) {
        val i = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, c.packageName)
        if (!tryStart(c, i)) openAppDetails(c)
    }

    val manufacturer: String = Build.MANUFACTURER.lowercase()

    fun manufacturerName(): String = when {
        manufacturer.contains("xiaomi") || manufacturer.contains("redmi") || manufacturer.contains("poco") -> "Xiaomi"
        manufacturer.contains("samsung") -> "Samsung"
        manufacturer.contains("motorola") -> "Motorola"
        manufacturer.contains("huawei") || manufacturer.contains("honor") -> "Huawei"
        manufacturer.contains("oppo") || manufacturer.contains("realme") || manufacturer.contains("oneplus") -> "Oppo/Realme"
        manufacturer.contains("vivo") -> "Vivo"
        manufacturer.contains("asus") -> "Asus"
        else -> Build.MANUFACTURER.replaceFirstChar { it.uppercase() }
    }

    /** Telas do fabricante que listam os apps com um botão de "início automático". */
    private fun autostartScreens(): List<ComponentName> = when (manufacturerName()) {
        "Xiaomi" -> listOf(ComponentName("com.miui.securitycenter", "com.miui.permcenter.autostart.AutoStartManagementActivity"))
        "Huawei" -> listOf(
            ComponentName("com.huawei.systemmanager", "com.huawei.systemmanager.startupmgr.ui.StartupNormalAppListActivity"),
            ComponentName("com.huawei.systemmanager", "com.huawei.systemmanager.optimize.process.ProtectActivity"),
        )
        "Oppo/Realme" -> listOf(
            ComponentName("com.coloros.safecenter", "com.coloros.safecenter.permission.startup.StartupAppListActivity"),
            ComponentName("com.oplus.safecenter", "com.oplus.safecenter.permission.startup.StartupAppListActivity"),
        )
        "Vivo" -> listOf(ComponentName("com.vivo.permissionmanager", "com.vivo.permissionmanager.activity.BgStartUpManagerActivity"))
        "Asus" -> listOf(
            ComponentName("com.asus.mobilemanager", "com.asus.mobilemanager.autostart.AutoStartActivity"),
            ComponentName("com.asus.mobilemanager", "com.asus.mobilemanager.entry.FunctionActivity"),
        )
        else -> emptyList() // Samsung, Motorola e outros: a página do próprio app é o lugar certo
    }

    /**
     * O que tocar na tela que vamos abrir. Para Samsung, Motorola e outros abrimos a
     * página do Muse WPP nas configurações (o app aparece com certeza ali).
     */
    fun optionalTip(): String = when (manufacturerName()) {
        "Xiaomi" -> "Vai abrir a lista \"Início automático\": ache o Muse WPP e ligue a chave. Se abrir a página do app, toque em \"Início automático\" e em \"Economia de bateria\" → \"Sem restrições\"."
        "Huawei" -> "Na lista, ache o Muse WPP, desligue \"Gerenciar automaticamente\" e deixe as 3 opções ligadas."
        "Oppo/Realme" -> "Na lista, ache o Muse WPP e ligue \"Início automático\". Depois permita \"Atividade em segundo plano\"."
        "Vivo" -> "Na lista, ache o Muse WPP e ligue o início automático (\"Alto consumo em segundo plano\")."
        "Samsung" -> "Vai abrir a página do Muse WPP. Toque em \"Bateria\" e escolha \"Irrestrito\". Se aparecer \"Pausar atividade do app se não for usado\" (ou \"Remover permissões\"), desligue."
        "Motorola" -> "Vai abrir a página do Muse WPP. Toque em \"Bateria\" (ou \"Uso da bateria do app\") e escolha \"Sem restrições\"."
        else -> "Vai abrir a página do Muse WPP. Em \"Bateria\", escolha \"Sem restrições\". Se aparecer \"Pausar atividade do app se não for usado\", desligue."
    }

    /** Abre a tela certa para a 3ª opção; se o fabricante não tiver, abre a página do app. */
    fun openOptionalSettings(c: Context) {
        for (cn in autostartScreens()) {
            if (tryStart(c, Intent().setComponent(cn))) return
        }
        openAppDetails(c)
    }

    fun openAppDetails(c: Context) {
        tryStart(c, Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${c.packageName}")))
    }

    /** Abre o WhatsApp (normal ou Business), se estiver instalado neste celular. */
    fun openWhatsApp(c: Context): Boolean {
        for (pkg in listOf("com.whatsapp", "com.whatsapp.w4b")) {
            val i = c.packageManager.getLaunchIntentForPackage(pkg) ?: continue
            if (tryStart(c, i)) return true
        }
        return false
    }

    fun hasWhatsApp(c: Context): Boolean =
        listOf("com.whatsapp", "com.whatsapp.w4b").any { c.packageManager.getLaunchIntentForPackage(it) != null }

    private fun tryStart(c: Context, i: Intent): Boolean = try {
        c.startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        true
    } catch (e: Exception) {
        false
    }
}
