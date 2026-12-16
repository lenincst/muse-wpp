package com.lecodaro.musewpp.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.lecodaro.musewpp.BuildConfig
import com.lecodaro.musewpp.Prefs
import com.lecodaro.musewpp.core.Core
import com.lecodaro.musewpp.core.CoreStatus
import com.lecodaro.musewpp.core.WaAccount
import com.lecodaro.musewpp.service.WppService
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        // Abrir o app liga o servidor (e deixa ligado dali em diante).
        Prefs.setEnabled(this, true)
        WppService.start(this)
        setContent { MuseTheme { App() } }
    }
}

private val Green = Color(0xFF1FA855)
private val Red = Color(0xFFD93025)
private val Amber = Color(0xFFB26A00)

@Composable
fun MuseTheme(content: @Composable () -> Unit) {
    val scheme = lightColorScheme(primary = Color(0xFF128C4A), secondary = Color(0xFF0B5E33), background = Color(0xFFF6F8F7))
    MaterialTheme(colorScheme = scheme, content = content)
}

/** Recompõe quando a tela volta (ex.: depois de liberar a bateria nas configurações). */
@Composable
fun rememberResumeTick(): Int {
    var tick by remember { mutableIntStateOf(0) }
    val owner = LocalLifecycleOwner.current
    DisposableEffect(owner) {
        val obs = LifecycleEventObserver { _, e -> if (e == Lifecycle.Event.ON_RESUME) tick++ }
        owner.lifecycle.addObserver(obs)
        onDispose { owner.lifecycle.removeObserver(obs) }
    }
    return tick
}

@Composable
fun App() {
    val ctx = LocalContext.current
    val status by Core.status.collectAsStateWithLifecycle()
    var setupDone by remember { mutableStateOf(Prefs.setupDone(ctx)) }
    var update by remember { mutableStateOf<UpdateInfo?>(null) }
    LaunchedEffect(Unit) { update = UpdateChecker.check() }

    Scaffold { pad ->
        Column(
            Modifier
                .padding(pad)
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 16.dp)
        ) {
            Text("Muse WPP", fontSize = 26.sp, fontWeight = FontWeight.Bold)
            Text("Seu WhatsApp conectado ao Muse", color = MaterialTheme.colorScheme.onSurfaceVariant)
            Spacer(Modifier.height(12.dp))
            update?.let { UpdateBanner(it) }
            if (!setupDone) {
                SetupWizard(status) {
                    Prefs.setSetupDone(ctx, true)
                    setupDone = true
                }
            } else {
                Home(status)
            }
            Spacer(Modifier.height(24.dp))
            Text(
                "Projeto independente, não oficial. Não tem ligação com WhatsApp ou Meta. Versão ${BuildConfig.VERSION_NAME}",
                fontSize = 12.sp, color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
    }
}

// ---------------- assistente de 3 passos ----------------

@Composable
fun SetupWizard(status: CoreStatus, onDone: () -> Unit) {
    val ctx = LocalContext.current
    var step by remember {
        mutableIntStateOf(
            when {
                status.loggedInCount == 0 -> 1
                !KeepAlive.requiredOk(ctx) -> 2
                else -> 3
            }
        )
    }
    Stepper(step)
    Spacer(Modifier.height(16.dp))
    when (step) {
        1 -> StepWhatsApp(status) { step = 2 }
        2 -> StepPermissions(onBack = { step = 1 }) { step = 3 }
        else -> StepMuse(status, onBack = { step = 2 }, onDone = onDone)
    }
}

@Composable
fun Stepper(step: Int) {
    val labels = listOf("WhatsApp", "Permissões", "Muse")
    Row(verticalAlignment = Alignment.CenterVertically) {
        labels.forEachIndexed { i, label ->
            val n = i + 1
            val active = n <= step
            Box(
                Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(if (active) MaterialTheme.colorScheme.primary else Color(0xFFD5DBD8)),
                contentAlignment = Alignment.Center
            ) { Text(if (n < step) "✓" else "$n", color = Color.White, fontWeight = FontWeight.Bold) }
            Spacer(Modifier.width(6.dp))
            Text(label, fontSize = 13.sp, fontWeight = if (n == step) FontWeight.Bold else FontWeight.Normal)
            if (n < labels.size) {
                Spacer(Modifier.width(6.dp))
                HorizontalDivider(Modifier.weight(1f))
                Spacer(Modifier.width(6.dp))
            }
        }
    }
}

@Composable
fun StepWhatsApp(status: CoreStatus, onNext: () -> Unit) {
    Card {
        Column(Modifier.padding(16.dp)) {
            Text("1. Conectar o WhatsApp", fontWeight = FontWeight.Bold, fontSize = 18.sp)
            Spacer(Modifier.height(8.dp))
            if (status.loggedInCount > 0) {
                status.accounts.filter { it.loggedIn }.forEach {
                    Text("✓ Conectado: ${it.phone}", color = Green, fontWeight = FontWeight.Bold)
                }
                Spacer(Modifier.height(12.dp))
                Button(onClick = onNext, modifier = Modifier.fillMaxWidth()) { Text("Continuar") }
                Text("Quer mais números? Depois você adiciona na tela principal.", fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            } else {
                AddNumber(status, onPaired = onNext)
            }
        }
    }
}

/** Gera o código de pareamento para conectar mais um número. */
@Composable
fun AddNumber(status: CoreStatus, onPaired: () -> Unit, onCancel: (() -> Unit)? = null) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var phone by remember { mutableStateOf("+55") }
    var code by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var baseline by remember { mutableIntStateOf(status.loggedInCount) }

    // avança sozinho quando o WhatsApp aceitar o código
    LaunchedEffect(status.loggedInCount) {
        if (code != null && status.loggedInCount > baseline) {
            code = null
            Toast.makeText(ctx, "WhatsApp conectado!", Toast.LENGTH_SHORT).show()
            onPaired()
        }
    }

    Text("Recomendamos um número só para isso (outro chip). Se o WhatsApp restringir o número, seu número pessoal fica a salvo.", fontSize = 14.sp)
    Spacer(Modifier.height(12.dp))
    OutlinedTextField(
        value = phone, onValueChange = { phone = it.filter { c -> c.isDigit() || c in "+ ()-" } },
        label = { Text("Número do WhatsApp (com DDI e DDD)") },
        placeholder = { Text("+55 11 99999-9999") },
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Phone),
        singleLine = true, modifier = Modifier.fillMaxWidth()
    )
    Spacer(Modifier.height(12.dp))
    Button(
        enabled = !busy && phone.count { it.isDigit() } >= 10,
        modifier = Modifier.fillMaxWidth(),
        onClick = {
            busy = true; error = null; code = null
            baseline = status.loggedInCount
            scope.launch {
                try {
                    if (!Core.isRunning()) withContext(Dispatchers.IO) { Core.start(ctx.applicationContext) }
                    code = withContext(Dispatchers.IO) { Core.pair(phone) }
                } catch (e: Exception) {
                    error = e.message ?: "Não deu certo. Confira a internet e tente de novo."
                } finally {
                    busy = false
                }
            }
        }
    ) { Text(if (busy) "Gerando código…" else if (code == null) "Gerar código" else "Gerar outro código") }
    onCancel?.let { TextButton(onClick = it, modifier = Modifier.fillMaxWidth()) { Text("Cancelar") } }
    error?.let { Spacer(Modifier.height(8.dp)); Text(it, color = Red) }
    code?.let { c ->
        Spacer(Modifier.height(16.dp))
        Text("Seu código:", fontSize = 14.sp)
        Text(
            if (c.length == 8) c.substring(0, 4) + "-" + c.substring(4) else c,
            fontSize = 40.sp, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace,
            letterSpacing = 4.sp, modifier = Modifier.fillMaxWidth(), textAlign = TextAlign.Center
        )
        Spacer(Modifier.height(8.dp))
        Button(
            onClick = { copy(ctx, "Código do WhatsApp", c.replace("-", ""), "Código copiado. Agora cole no WhatsApp") },
            modifier = Modifier.fillMaxWidth().height(52.dp)
        ) { Text("Copiar código", fontSize = 17.sp, fontWeight = FontWeight.Bold) }
        if (KeepAlive.hasWhatsApp(ctx)) {
            Spacer(Modifier.height(6.dp))
            OutlinedButton(onClick = { KeepAlive.openWhatsApp(ctx) }, modifier = Modifier.fillMaxWidth()) {
                Text("Abrir o WhatsApp")
            }
        }
        Spacer(Modifier.height(12.dp))
        Text("No WhatsApp desse número:", fontWeight = FontWeight.Bold)
        Text("1. Toque em ⋮ (ou Configurações) → Aparelhos conectados")
        Text("2. Toque em Conectar um aparelho")
        Text("3. Embaixo da câmera, toque em Conectar com número de telefone")
        Text("4. Cole (ou digite) o código acima")
        Spacer(Modifier.height(8.dp))
        Text("O código vale cerca de 2 minutos. Esta tela avança sozinha quando conectar.", fontSize = 13.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant)
        if (status.pairing) {
            Spacer(Modifier.height(8.dp))
            LinearProgressIndicator(Modifier.fillMaxWidth())
        }
    }
}

@Composable
fun StepPermissions(onBack: () -> Unit, onNext: () -> Unit) {
    val ctx = LocalContext.current
    val tick = rememberResumeTick()
    var granted by remember(tick) { mutableStateOf(KeepAlive.requiredOk(ctx)) }
    Card {
        Column(Modifier.padding(16.dp)) {
            Text("2. Permissões", fontWeight = FontWeight.Bold, fontSize = 18.sp)
            Spacer(Modifier.height(4.dp))
            Text("O celular vira um pequeno servidor. Sem as duas primeiras, o Android desliga o app e o Muse perde o acesso.", fontSize = 14.sp)
            Spacer(Modifier.height(12.dp))
            KeepAliveItems(onChange = { granted = KeepAlive.requiredOk(ctx) })
            Spacer(Modifier.height(16.dp))
            Row {
                OutlinedButton(onClick = onBack) { Text("Voltar") }
                Spacer(Modifier.width(12.dp))
                Button(onClick = onNext, enabled = granted, modifier = Modifier.weight(1f)) { Text("Continuar") }
            }
            if (!granted) {
                Spacer(Modifier.height(6.dp))
                Text("Libere as duas obrigatórias para continuar.", fontSize = 13.sp, color = Amber)
            }
        }
    }
}

@Composable
fun KeepAliveItems(onChange: () -> Unit = {}) {
    val ctx = LocalContext.current
    val tick = rememberResumeTick()
    var notifOk by remember(tick) { mutableStateOf(KeepAlive.notificationsOk(ctx)) }
    val batteryOk = remember(tick) { KeepAlive.batteryOk(ctx) }
    LaunchedEffect(tick, notifOk) { onChange() }
    val notifLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        notifOk = ok
        // se a pessoa já tinha negado, o Android não pergunta de novo: abre a tela do app
        if (!ok) KeepAlive.openNotificationSettings(ctx)
    }

    PermissionRow("Notificações", "OBRIGATÓRIO", "Mostra o aviso fixo \"Muse WPP ativo\", que mantém o servidor ligado.", notifOk) {
        if (android.os.Build.VERSION.SDK_INT >= 33) notifLauncher.launch(android.Manifest.permission.POST_NOTIFICATIONS)
        else KeepAlive.openNotificationSettings(ctx)
    }
    PermissionRow("Bateria sem restrição", "OBRIGATÓRIO", "Deixa funcionar com a tela desligada. Na janela que abrir, toque em Permitir.", batteryOk) {
        KeepAlive.requestBattery(ctx)
    }
    PermissionRow(
        "Início automático (${KeepAlive.manufacturerName()})", "OPCIONAL", KeepAlive.optionalTip(), null
    ) { KeepAlive.openOptionalSettings(ctx) }
    Spacer(Modifier.height(4.dp))
    Text("Dica: deixe o celular no carregador e no Wi-Fi. Ele volta sozinho se reiniciar.", fontSize = 13.sp,
        color = MaterialTheme.colorScheme.onSurfaceVariant)
}

@Composable
fun PermissionRow(title: String, badge: String, desc: String, ok: Boolean?, onClick: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(title, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.width(6.dp))
                val required = badge == "OBRIGATÓRIO"
                Text(
                    badge, fontSize = 10.sp, fontWeight = FontWeight.Bold,
                    color = if (required) Color.White else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.clip(RoundedCornerShape(4.dp))
                        .background(if (required) Amber else Color(0xFFE3E8E5)).padding(horizontal = 5.dp, vertical = 1.dp)
                )
            }
            Text(desc, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Spacer(Modifier.width(8.dp))
        if (ok == true) Text("✓ OK", color = Green, fontWeight = FontWeight.Bold)
        else FilledTonalButton(onClick = onClick) { Text(if (ok == null) "Abrir" else "Liberar") }
    }
}

@Composable
fun StepMuse(status: CoreStatus, onBack: () -> Unit, onDone: () -> Unit) {
    Card {
        Column(Modifier.padding(16.dp)) {
            Text("3. Conectar ao Muse", fontWeight = FontWeight.Bold, fontSize = 18.sp)
            Spacer(Modifier.height(10.dp))
            CopyPromptButton(status)
            Spacer(Modifier.height(12.dp))
            MuseHowTo()
            Spacer(Modifier.height(16.dp))
            Row {
                OutlinedButton(onClick = onBack) { Text("Voltar") }
                Spacer(Modifier.width(12.dp))
                Button(onClick = onDone, modifier = Modifier.weight(1f)) { Text("Pronto") }
            }
        }
    }
}

/**
 * Os dois botões do Muse, na ordem de uso:
 * 1) prompt completo (cola no chat); 2) chave da API (cola na tela de credenciais do Muse).
 */
@Composable
fun CopyPromptButton(status: CoreStatus) {
    val ctx = LocalContext.current
    val ready = status.mcpUrl.isNotEmpty() && status.apiKey.isNotEmpty()
    Button(
        enabled = ready,
        onClick = {
            copy(ctx, "Prompt para o Muse", MusePrompt.build(status.mcpUrl, status.accounts.filter { it.loggedIn }.map { it.phone }),
                "Prompt copiado! Cole numa conversa do Muse e envie")
        },
        modifier = Modifier.fillMaxWidth().height(60.dp),
        shape = RoundedCornerShape(14.dp)
    ) {
        Text(if (ready) "1. Copiar prompt completo para o Muse" else "Preparando…", fontSize = 16.sp, fontWeight = FontWeight.Bold,
            textAlign = TextAlign.Center)
    }
    Text("Cole numa conversa nova do Muse e envie.", fontSize = 13.sp,
        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 2.dp, bottom = 10.dp))
    Button(
        enabled = ready,
        onClick = { copy(ctx, "Chave da API", status.apiKey, "Chave copiada! Cole no campo \"Chave da API\" do Muse") },
        modifier = Modifier.fillMaxWidth().height(60.dp),
        shape = RoundedCornerShape(14.dp),
        colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.secondary)
    ) {
        Text("2. Copiar chave da API", fontSize = 16.sp, fontWeight = FontWeight.Bold, textAlign = TextAlign.Center)
    }
    Text("Quando o Muse abrir \"Armazenamento seguro de credenciais\", volte aqui, toque neste botão, cole no campo \"Chave da API\" e toque em Adicionar.",
        fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 2.dp))
}

@Composable
fun MuseHowTo() {
    Text("Como usar:", fontWeight = FontWeight.Bold)
    Text("1. Toque em \"1. Copiar prompt completo\". Abra o Muse, comece uma conversa nova, cole e envie.")
    Text("2. O Muse abre a tela \"Armazenamento seguro de credenciais\" (o primeiro campo já vem com lecodaro.com).")
    Text("3. Volte ao Muse WPP, toque em \"2. Copiar chave da API\", volte ao Muse, cole no campo \"Chave da API\" e toque em Adicionar.")
    Text("4. Quando o Muse pedir para usar o WhatsApp, toque em Permitir (ou Permitir sempre, se aparecer).")
    Spacer(Modifier.height(8.dp))
    Text(
        "Se o Muse ficar \"aguardando aprovação\" e o botão não aparecer no chat: abra o menu do Muse → Configurações → Conectores → WhatsApp e libere o acesso (escolha \"Permitir sempre\", se a sua conta tiver essa opção).",
        fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant
    )
    Spacer(Modifier.height(8.dp))
    Text("⚠ O prompt e a chave dão acesso ao seu WhatsApp. Não mande para ninguém. Se vazar, toque em \"Gerar link novo\".",
        fontSize = 13.sp, color = Red)
}

fun copy(ctx: Context, label: String, value: String, toast: String = "Copiado") {
    ctx.getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText(label, value))
    Toast.makeText(ctx, toast, Toast.LENGTH_LONG).show()
}

// ---------------- tela principal ----------------

@Composable
fun Home(status: CoreStatus) {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    val logs by Core.logs.collectAsStateWithLifecycle()
    val tick = rememberResumeTick()
    val permsOk = remember(tick) { KeepAlive.requiredOk(ctx) }
    var confirmKey by remember { mutableStateOf(false) }
    var removing by remember { mutableStateOf<WaAccount?>(null) }
    var adding by remember { mutableStateOf(false) }
    var showLogs by remember { mutableStateOf(false) }
    var showHelp by remember { mutableStateOf(false) }
    var showMuse by remember { mutableStateOf(false) }

    // 1) o mais importante primeiro
    CopyPromptButton(status)
    Text("Um link e uma chave servem para todos os seus números.", fontSize = 13.sp,
        color = MaterialTheme.colorScheme.onSurfaceVariant, modifier = Modifier.padding(top = 6.dp))
    Spacer(Modifier.height(12.dp))

    if (!permsOk) {
        Card(colors = CardDefaults.cardColors(containerColor = Color(0xFFFFF4D6))) {
            Column(Modifier.padding(16.dp)) {
                Text("Falta liberar permissões", fontWeight = FontWeight.Bold, color = Color(0xFF6B4E00))
                KeepAliveItems()
            }
        }
        Spacer(Modifier.height(12.dp))
    }

    // 2) situação
    Card {
        Column(Modifier.padding(16.dp)) {
            Indicator("Ligação com o Muse", status.relay,
                if (status.relay) "Pronto para o Muse acessar" else "Sem internet ou tentando de novo")
            Indicator("Servidor neste celular", status.server, if (status.server) "Ligado" else "Desligado")
        }
    }
    Spacer(Modifier.height(12.dp))

    // 3) meus números
    Card {
        Column(Modifier.padding(16.dp)) {
            Text("Meus números", fontWeight = FontWeight.Bold, fontSize = 16.sp)
            Spacer(Modifier.height(4.dp))
            if (status.accounts.isEmpty()) {
                Text("Nenhum número conectado ainda.", color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            status.accounts.forEach { acc ->
                Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.size(14.dp).clip(CircleShape).background(if (acc.connected) Green else Red))
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text(acc.phone, fontWeight = FontWeight.SemiBold)
                        Text(
                            when {
                                acc.connected -> if (acc.pushName.isNotBlank()) "Conectado · ${acc.pushName}" else "Conectado"
                                !acc.loggedIn -> "Desconectado pelo WhatsApp. Adicione de novo."
                                else -> "Reconectando…"
                            }, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    TextButton(onClick = { removing = acc }) { Text("Remover", color = Red) }
                }
            }
            Spacer(Modifier.height(8.dp))
            if (adding) {
                HorizontalDivider()
                Spacer(Modifier.height(12.dp))
                Text("Adicionar número", fontWeight = FontWeight.Bold)
                Spacer(Modifier.height(6.dp))
                AddNumber(status, onPaired = { adding = false }, onCancel = { adding = false })
            } else {
                Button(onClick = { adding = true }, modifier = Modifier.fillMaxWidth()) { Text("+ Adicionar número") }
            }
        }
    }
    Spacer(Modifier.height(12.dp))

    OutlinedButton(onClick = { showMuse = !showMuse }, modifier = Modifier.fillMaxWidth()) { Text("Como conectar no Muse") }
    AnimatedVisibility(showMuse) { Card { Column(Modifier.padding(16.dp)) { MuseHowTo() } } }
    OutlinedButton(onClick = { showHelp = !showHelp }, modifier = Modifier.fillMaxWidth()) { Text("Permissões e manter ligado") }
    AnimatedVisibility(showHelp) { Card { Column(Modifier.padding(16.dp)) { KeepAliveItems() } } }
    OutlinedButton(onClick = { confirmKey = true }, modifier = Modifier.fillMaxWidth()) { Text("Gerar link novo") }
    Spacer(Modifier.height(8.dp))
    TextButton(onClick = { showLogs = !showLogs }) { Text(if (showLogs) "Esconder registro ▲" else "Ver registro ▼") }
    AnimatedVisibility(showLogs) {
        Text(
            logs.takeLast(80).reversed().joinToString("\n").ifEmpty { "(vazio)" },
            fontFamily = FontFamily.Monospace, fontSize = 11.sp,
            modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).background(Color(0xFF1E2522)).padding(10.dp),
            color = Color(0xFFCFE8DA)
        )
    }

    if (confirmKey) AlertDialog(
        onDismissRequest = { confirmKey = false },
        title = { Text("Gerar link novo?") },
        text = { Text("O link e a chave atuais param de funcionar na hora. Depois apague o conector WhatsApp no Muse e conecte de novo (prompt + chave).") },
        confirmButton = {
            TextButton(onClick = {
                confirmKey = false
                scope.launch(Dispatchers.IO) { runCatching { Core.regenerateKey() } }
            }) { Text("Gerar") }
        },
        dismissButton = { TextButton(onClick = { confirmKey = false }) { Text("Cancelar") } }
    )
    removing?.let { acc ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text("Remover ${acc.phone}?") },
            text = { Text("O Muse para de acessar este número e o histórico dele salvo no app é apagado. Os outros números continuam.") },
            confirmButton = {
                TextButton(onClick = {
                    removing = null
                    scope.launch(Dispatchers.IO) { runCatching { Core.removeAccount(acc.id) } }
                }) { Text("Remover", color = Red) }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Cancelar") } }
        )
    }
}

@Composable
fun Indicator(title: String, ok: Boolean, detail: String) {
    Row(Modifier.padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(14.dp).clip(CircleShape).background(if (ok) Green else Red))
        Spacer(Modifier.width(12.dp))
        Column {
            Text(title, fontWeight = FontWeight.SemiBold)
            Text(detail, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
fun UpdateBanner(u: UpdateInfo) {
    val ctx = LocalContext.current
    Card(colors = CardDefaults.cardColors(containerColor = Color(0xFFFFF4D6))) {
        Column(Modifier.padding(16.dp)) {
            Text("Versão nova disponível: ${u.versionName}", fontWeight = FontWeight.Bold, color = Color(0xFF6B4E00))
            if (u.notes.isNotBlank()) Text(u.notes, fontSize = 13.sp)
            TextButton(onClick = {
                ctx.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(u.apkUrl.ifBlank { BuildConfig.SITE_BASE })))
            }) { Text("Baixar atualização") }
        }
    }
    Spacer(Modifier.height(12.dp))
}
