package com.lecodaro.musewpp.ui

/**
 * O texto que a pessoa cola no Muse. Vai tudo junto: como conectar e como usar.
 * O Muse sempre abre a tela "Armazenamento seguro de credenciais" e exige a "Chave da API":
 * a pessoa cola a chave pelo botão "Copiar chave da API". A chave também vai no link, então
 * funciona mesmo que o Muse mande a chave num cabeçalho diferente.
 */
object MusePrompt {
    fun build(mcpUrl: String, phones: List<String>): String {
        val numeros = if (phones.isEmpty()) "" else
            "\nNúmeros de WhatsApp conectados agora: ${phones.joinToString(", ")}.\n"
        return """
Quero conectar meu WhatsApp a você. Crie um conector personalizado (Custom Connector) para um servidor MCP remoto e conecte agora, com estes dados:

Nome: WhatsApp
Transporte: remote streamable HTTP
URL: $mcpUrl
Autenticação: chave de API (cabeçalho X-API-Key). Abra a tela segura de credenciais para eu colar a chave: ela já está copiada no app Muse WPP. Não peça a chave aqui no chat.
$numeros
Assim que conectar:
1. Use a ferramenta whatsapp_status e me diga quais números estão conectados.
2. Use list_chats e me mostre minhas 5 conversas mais recentes.

Regras para usar este conector, sempre:
- Posso ter mais de um número de WhatsApp conectado. Ao ler, você pode olhar todos. Ao enviar, use o parâmetro "numero"; se eu não disser de qual número enviar, pergunte.
- Antes de enviar qualquer mensagem ou arquivo, me mostre de qual número sai, para quem vai e o texto, e espere eu confirmar.
- Para achar alguém, use search_contacts. Nunca invente número de telefone.
- Se aparecer "celular desconectado", me avise que o celular com o app Muse WPP está desligado ou sem internet.
- Se aparecer "acesso negado", me avise que preciso copiar o prompt de novo no app Muse WPP.
- Se der para escolher a aprovação deste conector, deixe como "permitir sempre", para eu não precisar aprovar cada leitura.
""".trim()
    }
}
