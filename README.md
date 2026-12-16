# Muse WPP

Transforma um celular Android em **servidor de WhatsApp** para o **Muse**, o assistente de IA da Meta, via **MCP**. O Muse passa a ler e responder suas mensagens, e dá para conectar **mais de um número** com **um link só**.

## Só quero usar

**Baixe o app aqui: https://lecodaro.com/muse-wpp**

1. Instale o APK no Android (8 ou mais novo).
2. **WhatsApp:** digite o número, toque em **Copiar código** e cole em *WhatsApp → Aparelhos conectados → Conectar com número de telefone*.
3. **Permissões:** libere *Notificações* e *Bateria sem restrição*, que são obrigatórias. O *Início automático* é opcional.
4. **Muse:** toque em **1. Copiar prompt completo para o Muse**, cole numa conversa do Muse e envie. O Muse abre a tela *Armazenamento seguro de credenciais*: toque em **2. Copiar chave da API** no app, cole no campo *Chave da API* e toque em *Adicionar*.

Para conectar outro número, use **Meus números → Adicionar número**. O link do Muse continua o mesmo.

> Projeto não oficial, sem ligação com o WhatsApp ou a Meta. Ele usa o protocolo do WhatsApp Web por meio da biblioteca [whatsmeow](https://github.com/tulir/whatsmeow). Há risco de o número ser restringido: prefira um número separado do pessoal. Não funciona em iPhone, porque o iOS não deixa um app ficar ligado como servidor.

## Quero montar o meu

Baixe o repositório e publique o relay e a página no seu domínio. O app aponta para o seu relay por meio de 3 parâmetros de build (veja [Hospedar o seu](#hospedar-o-seu)).

### Arquitetura

```
 Muse (nuvem da Meta)
   │  HTTPS  POST https://SEU-DOMINIO/muse-wpp/mcp/<id>/<chave>
   ▼
 nginx ──► relay (Go, 127.0.0.1:8787)
              │  confere o hash da chave e o limite por aparelho
              │  usa o WebSocket que o PRÓPRIO celular abriu (conexão de saída)
              ▼
 Celular Android ── app Muse WPP
     Foreground Service ──► núcleo Go (.aar via gomobile), no mesmo processo
                              ├─ whatsmeow → WhatsApp, um por número (pareado por código)
                              ├─ servidor MCP (SDK oficial em Go, Streamable HTTP sem estado)
                              ├─ SQLite (Go puro): sessão e histórico, separados por número
                              └─ cliente do túnel (reconexão com backoff, ping a cada 25 s)
```

- **Por que Go:** o núcleo vira um único binário nativo (arm64 e armv7), sem runtime e sem código nativo de terceiros. O nodejs-mobile parou no Node 18, e as bibliotecas de WhatsApp em Node exigem Node 20 ou mais novo. As ferramentas MCP seguem as do [OpenWA](https://github.com/rmyndharis/OpenWA) (MIT), que serviu de referência; nenhum código dele foi copiado.
- **Por que um relay:** o Muse só alcança URLs HTTPS públicas, e celular não tem IP público. Por isso o celular abre uma conexão de saída até o relay, que apenas repassa os pedidos. O relay **não guarda mensagens**: guarda só o `sha256` da chave e do segredo de cada aparelho.
- **Vários números:** cada número tem sua sessão e seu histórico em `contas/<id>/`, mas todos ficam atrás do mesmo servidor MCP e do mesmo link. As ferramentas aceitam o parâmetro opcional `numero`.
  - Para ler, sem `numero` o app consulta todos os números e diz de qual veio cada conversa.
  - Para enviar, `numero` é obrigatório quando há mais de um número, para a mensagem nunca sair pelo número errado.

### Segurança

| Item | Como funciona |
|---|---|
| Link do Muse | `/mcp/<id>/<chave>`. O id tem 128 bits e a chave (`mwpp_…`) tem 256 bits. O link inteiro é o segredo. |
| Chave no link **e** na tela do Muse | O Muse sempre exige a "Chave da API" na tela de credenciais dele, e o app tem um botão para copiá-la. A chave também vai no link, então funciona seja qual for o cabeçalho que o Muse usa para enviá-la. |
| Chave no relay | O relay guarda só o hash. A chave também é conferida **no celular**, como defesa extra. |
| Link errado | `403`, sem `WWW-Authenticate`, para o cliente não abrir uma tela de login que não existe. |
| Chave no cabeçalho | Continua aceita em `/mcp/<id>` com `X-API-Key` ou `Bearer`. Nesse caso, chave errada recebe `401`. |
| Logs | O exemplo de nginx desliga o `access_log` em `/mcp/`, para a chave não ficar gravada em arquivo. |
| Segredo do aparelho | 256 bits e nunca sai do celular. Impede que outro aparelho tome o id no relay. |
| Celular offline | `503`, com o erro JSON-RPC "celular desconectado…". |
| Limites | 120 pedidos por minuto por aparelho (rajada de 40) e 10 cadastros novos por IP por hora. |
| Dados no celular | Ficam no armazenamento protegido do app (*device protected*), sem backup do Android (`allowBackup=false`). |
| Link vazou | No app, toque em "Gerar link novo": o link antigo para na hora. |

### Ferramentas MCP

| Ferramenta | O que faz |
|---|---|
| `whatsapp_status` | Lista os números conectados e se cada um está online |
| `list_chats` | Lista as conversas recentes de todos os números ou de um, com filtros `unread_only` e `query` |
| `read_messages` | Lê uma conversa por JID, número ou nome. Sem `numero`, procura em todos. Aceita `limit`, `before` e `mark_as_read` |
| `send_text` | Envia texto, com `numero` (obrigatório se houver mais de um número) e resposta citada opcional |
| `send_media` | Envia imagem, vídeo, áudio ou documento por `url` ou `base64_data`, até 16 MB |
| `search_contacts` | Busca contatos e grupos por nome ou número |
| `mark_as_read` | Marca a conversa como lida |

O WhatsApp não guarda histórico para aparelhos conectados. Por isso o app salva localmente o histórico recente que chega ao parear e tudo o que entra depois. Mensagens com mais de 90 dias são apagadas.

### Ligar sozinho e não morrer

- `BootReceiver` escuta `LOCKED_BOOT_COMPLETED`, `BOOT_COMPLETED` e `MY_PACKAGE_REPLACED`. Como os dados ficam no armazenamento *device protected*, o servidor volta **antes do primeiro desbloqueio**.
- O foreground service é do tipo **`specialUse`**. O tipo `dataSync` tem limite de 6 horas por dia no Android 15.
- Também usa wake lock parcial, Wi-Fi lock, `START_STICKY` e um vigia por `AlarmManager` a cada ~15 minutos.
- O `NetworkCallback` reconecta na hora quando a rede muda.
- Permissões: *Notificações* e *Bateria sem restrição* são obrigatórias. O *Início automático* é opcional:
  - Xiaomi, Huawei, Oppo/Realme, Vivo e Asus: o app abre a lista do fabricante.
  - Samsung, Motorola e outros: o app abre a página do próprio Muse WPP nas configurações, com a instrução do que tocar.

### Estrutura

```
tunnel/        protocolo celular ↔ relay + cliente do túnel (Go)
relay/         relay HTTP/WebSocket + testes + Dockerfile
server/core/   núcleo do celular: contas (números), WhatsApp, histórico, ferramentas MCP
server/mobile/ API exportada para o Android (gomobile bind)
app-android/   app Kotlin + Jetpack Compose
site/          página de download (modelo; o build gera site/dist)
deploy/        exemplos: docker-compose, serviço systemd e nginx
scripts/       build-aar.sh, create-keystore.sh, release.sh
```

### Compilar

Requisitos: Go 1.27+, JDK 17, Android SDK 35 + NDK 27 e `gomobile`.

```bash
go test -race ./...                         # testes do relay e das ferramentas (WhatsApp simulado)
./scripts/build-aar.sh                      # gera app-android/app/libs/musewpp.aar
cd app-android && ./gradlew assembleDebug   # APK de teste (com.lecodaro.musewpp.debug)
```

Sem o Android SDK na máquina, use o GitHub Actions. Na aba **Actions → CI → Run workflow**:
- `tipo = teste` gera um APK de teste;
- `tipo = release` gera o APK assinado e a pasta `site-dist`.

Relay local para testar no emulador:

```bash
go run ./relay/cmd/muse-wpp-relay              # escuta em 127.0.0.1:8787
cd app-android && ./gradlew assembleDebug \
   -PrelayUrl=ws://10.0.2.2:8787/muse-wpp/tunnel -PpublicBase=http://localhost:8787/muse-wpp/mcp/
```

### Hospedar o seu

1. **Relay:** use `docker compose -f deploy/docker-compose.yml up -d --build` ou o serviço systemd em `deploy/muse-wpp-relay.service`.
2. **nginx:** copie `deploy/nginx.example.conf` para o `server` 443 do seu domínio, rode `nginx -t` e recarregue. Confira com `curl https://SEU-DOMINIO/muse-wpp/healthz`.
3. **App apontando para o seu domínio:** compile com os 3 parâmetros abaixo e `SITE_BASE=https://SEU-DOMINIO/muse-wpp/`:
   ```bash
   ./gradlew assembleRelease -PrelayUrl=wss://SEU-DOMINIO/muse-wpp/tunnel \
     -PpublicBase=https://SEU-DOMINIO/muse-wpp/mcp/ -PsiteBase=https://SEU-DOMINIO/muse-wpp/
   ```
4. **Página:** publique o conteúdo de `site/dist/` em `/var/www/muse-wpp/`. Mantenha os APKs antigos, para links antigos não quebrarem.

### Assinatura (keystore)

- A keystore fica **fora do repositório**, em `~/.secrets/muse-wpp/`: o arquivo `muse-wpp-release.jks` e o `keystore.properties` com a senha. Para criar, rode `./scripts/create-keystore.sh`.
- **Faça backup dos dois arquivos.** Sem eles, as atualizações não instalam por cima da versão anterior.
- No GitHub Actions, a keystore vem dos secrets `MUSEWPP_KEYSTORE_BASE64` (gerado com `base64 -w0 muse-wpp-release.jks`) e `MUSEWPP_KEYSTORE_PASSWORD`.

### Publicar uma versão nova

1. Use o GitHub Actions com `tipo = release` e a versão (ex.: `1.2.0`), ou rode `./scripts/release.sh 1.2.0 10200 "o que mudou"`. O `versionCode` é um inteiro que **sempre sobe**: o CI calcula a partir da versão (1.2.0 vira 10200).
   O resultado é `site/dist/`, com `index.html`, `version.json` e `muse-wpp-<versão>.apk`.
2. Publique `site/dist/*` no servidor.
3. Os apps instalados leem `version.json` ao abrir e mostram o aviso "Versão nova disponível".

### Debug

- **No app:** a tela principal mostra a ligação com o Muse, cada número com a bolinha verde ou vermelha e a opção "Ver registro".
- **Logcat:** `adb logcat -s WppService BootReceiver GoLog`.
- **Testar o MCP à mão:**
  ```bash
  curl -s "https://SEU-DOMINIO/muse-wpp/mcp/<id>/<chave>" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
  ```

## Licenças de terceiros

- whatsmeow: MPL-2.0, usado sem modificações.
- MCP Go SDK: MIT. coder/websocket: ISC. modernc.org/sqlite: BSD-3.
- OpenWA (MIT, © rmyndharis): referência para o conjunto de ferramentas.
