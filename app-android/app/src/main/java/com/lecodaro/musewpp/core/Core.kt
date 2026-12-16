package com.lecodaro.musewpp.core

import android.content.Context
import com.lecodaro.musewpp.BuildConfig
import com.lecodaro.musewpp.core.mobile.Listener
import com.lecodaro.musewpp.core.mobile.Mobile
import com.lecodaro.musewpp.safeStorage
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import org.json.JSONObject
import java.io.File

/** Um número de WhatsApp conectado neste celular. */
data class WaAccount(
    val id: String,
    val phone: String,
    val pushName: String,
    val state: String,
    val connected: Boolean,
    val loggedIn: Boolean,
)

data class CoreStatus(
    val server: Boolean = false,
    val accounts: List<WaAccount> = emptyList(),
    val pairing: Boolean = false,
    val relay: Boolean = false,
    val relayDetail: String = "",
    /** Link completo para o Muse, já com a chave dentro. */
    val mcpUrl: String = "",
    /** A mesma chave que vai no link; o Muse pede ela na tela "Armazenamento seguro de credenciais". */
    val apiKey: String = "",
) {
    val connectedCount: Int get() = accounts.count { it.connected }
    val loggedInCount: Int get() = accounts.count { it.loggedIn }

    companion object {
        fun parse(json: String): CoreStatus = try {
            val o = JSONObject(json)
            val arr = o.optJSONArray("accounts")
            val accs = (0 until (arr?.length() ?: 0)).map { i ->
                val a = arr!!.getJSONObject(i)
                WaAccount(
                    id = a.optString("id"),
                    phone = a.optString("phone"),
                    pushName = a.optString("push_name"),
                    state = a.optString("state"),
                    connected = a.optBoolean("connected"),
                    loggedIn = a.optBoolean("logged_in"),
                )
            }
            CoreStatus(
                server = o.optBoolean("server"),
                accounts = accs,
                pairing = o.optBoolean("pairing"),
                relay = o.optBoolean("relay"),
                relayDetail = o.optString("relay_detail"),
                mcpUrl = o.optString("mcp_url"),
                apiKey = o.optString("api_key"),
            )
        } catch (e: Exception) {
            CoreStatus()
        }
    }
}

/** Ponte com o núcleo em Go (WhatsApp + MCP + túnel), que roda dentro do processo do app. */
object Core {
    private val _status = MutableStateFlow(CoreStatus())
    val status: StateFlow<CoreStatus> = _status.asStateFlow()

    private val _logs = MutableStateFlow<List<String>>(emptyList())
    val logs: StateFlow<List<String>> = _logs.asStateFlow()

    private val listener = object : Listener {
        override fun onStatus(statusJSON: String) {
            _status.value = CoreStatus.parse(statusJSON)
        }

        override fun onLog(line: String) {
            _logs.update { (it + line).takeLast(300) }
        }
    }

    @Synchronized
    fun start(context: Context) {
        if (Mobile.isRunning()) return
        val dir = File(context.safeStorage().filesDir, "core").apply { mkdirs() }
        Mobile.start(dir.absolutePath, BuildConfig.RELAY_URL, BuildConfig.PUBLIC_BASE, BuildConfig.VERSION_NAME, listener)
        _logs.value = Mobile.logs().lines().filter { it.isNotBlank() }
        refresh()
    }

    fun isRunning(): Boolean = Mobile.isRunning()

    @Synchronized
    fun stop() {
        Mobile.stop()
        _status.value = CoreStatus()
    }

    fun refresh() {
        _status.value = CoreStatus.parse(Mobile.status())
    }

    /** Bloqueante (rede): chame fora da thread principal. Conecta mais um número. */
    fun pair(phone: String): String = Mobile.pair(phone)

    /** Desconecta o número e apaga o histórico dele neste celular. */
    fun removeAccount(id: String) {
        Mobile.removeAccount(id)
        refresh()
    }

    fun regenerateKey() {
        Mobile.regenerateKey()
        refresh()
    }

    fun reconnect() = Mobile.reconnect()
}
