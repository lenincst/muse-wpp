package com.lecodaro.musewpp.ui

import com.lecodaro.musewpp.BuildConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

data class UpdateInfo(val versionName: String, val apkUrl: String, val notes: String)

/** Confere em lecodaro.com/muse-wpp/version.json se há versão nova. */
object UpdateChecker {
    suspend fun check(): UpdateInfo? = withContext(Dispatchers.IO) {
        try {
            val conn = URL(BuildConfig.SITE_BASE + "version.json").openConnection() as HttpURLConnection
            conn.connectTimeout = 10_000
            conn.readTimeout = 10_000
            conn.setRequestProperty("Cache-Control", "no-cache")
            conn.inputStream.use { stream ->
                val o = JSONObject(stream.readBytes().decodeToString())
                if (o.optInt("versionCode") > BuildConfig.VERSION_CODE) {
                    UpdateInfo(o.optString("versionName"), o.optString("apkUrl"), o.optString("notes"))
                } else null
            }
        } catch (e: Exception) {
            null
        }
    }
}
