# Runbook de Produção — Primeiro Deploy

- **Projeto:** Agenda Clubber Lite (`github.com/magalz/agenda-clubber-lite`)
- **Tarefa:** `ACL-151`
- **Público:** um operador, na primeira subida em produção
- **Destino:** uma VM OCI ARM64 (Vinhedo), Podman Compose, uma única instância do app, publicada em `https://agendaclubber.magalz.space` por um Cloudflare Tunnel (`cloudflared` na mesma stack)
- **Idioma:** pt-BR (documentação de produto); comandos, nomes de variáveis e código ficam em inglês

> **Nada deste runbook foi executado no host.** Ele foi escrito a partir do código e dos arquivos de `deploy/` do repositório. Cada comando que depende do host, do Cloudflare ou do SMTP2GO e que ninguém rodou antes vem marcado com **`não validado: conferir no primeiro deploy`**. Quando um passo falhar, o que está escrito aqui perde para o que o host mostrar: corrija o runbook depois.

Os fatos não óbvios citam o arquivo de origem entre parênteses.

## 1. O que cobre e não cobre

**Cobre**, em ordem: variáveis de ambiente, o compose de referência, MongoDB com autenticação, build da imagem arm64, Cloudflare (Tunnel, Access, rate limit, HSTS), o primeiro Admin, o teste de fumaça, logs e o checklist de go-live.

**Não cobre** (está em [`production-operations.md`](production-operations.md)): backup e restauração, upgrade, rollback e exclusão de conta. O checklist final exige um backup restaurado antes do go-live, mas o procedimento mora lá.

**Não cobre** também: a bateria de UAT ([`pre-deploy-uat-runbook.md`](pre-deploy-uat-runbook.md), que roda numa stack isolada, antes deste runbook), a configuração do restante da `magalz-infra` e a escolha do domínio.

**Decisões já tomadas** (não refazer aqui):

- **Uma instância só.** Os limitadores de taxa vivem na memória do processo e os jobs diários rodam dentro dele (`internal/web/app.go`, `cmd/agenda/main.go`). Duas instâncias dobrariam os limites e rodariam os jobs duas vezes.
- MongoDB em réplica set de um nó, com autenticação e keyFile, só na rede do compose, sem porta publicada.
- O app também não publica porta: só o `cloudflared` o alcança, em `http://app:8120`.

## 2. Pré-requisitos

| Item | Detalhe |
|---|---|
| VM | OCI ARM64 (Ampere), Linux, com relógio sincronizado (NTP). Os tokens e a expiração de senha dependem do horário. |
| Rede da VM | Nenhuma porta de entrada além de SSH. O tunnel só faz conexões de saída. Não abra 8120 nem 27017. |
| Podman | Podman rootless e um provedor de compose (`docker-compose` ou `podman-compose`). `não validado: conferir no primeiro deploy` qual provedor `podman compose` usa e se ele aceita `ipam` com `subnet` e `ipv4_address` (seção 4). |
| Reinício após reboot | `loginctl enable-linger <usuario>` e `systemctl --user enable --now podman-restart.service`, para `restart: unless-stopped` valer depois de um reboot. `não validado: conferir no primeiro deploy`. |
| Código | Checkout do repositório na VM, na revisão a publicar (commit anotado). Usado só para construir a imagem. |
| Cloudflare | A zona `magalz.space` na conta, com Zero Trust (Tunnel e Access). |
| SMTP2GO | Conta com os itens da seção 3.2. |
| Ferramentas | `git`, `openssl`, `curl`. |

Layout sugerido na VM (nada disso entra no Git):

```text
~/agenda/
  compose.prod.yml        # seção 4
  .env                    # app (modo 0600)
  .env.mongo              # senha do root do Mongo, só para o healthcheck (modo 0600)
  .env.tunnel             # TUNNEL_TOKEN (modo 0600)
  secrets/mongo-keyfile   # keyFile do replica set (modo 0400, dono do usuário 999 do container)
~/agenda-src/             # checkout do repositório (build da imagem)
```

## 3. Variáveis de ambiente de produção

A lista é a de `internal/config/config.go` mais `.env.example`. O app lê a configuração só do ambiente; segredos ficam apenas em arquivos `.env*` fora do Git. Nunca coloque segredo em argumento de linha de comando, no log ou no Git.

```sh
umask 077
touch ~/agenda/.env ~/agenda/.env.mongo ~/agenda/.env.tunnel
chmod 0600 ~/agenda/.env ~/agenda/.env.mongo ~/agenda/.env.tunnel
```

### 3.1 Tabela

| Variável | Valor em produção | Segredo | Fonte e observações |
|---|---|---|---|
| `APP_ENV` | `prod` (o padrão) | não | `config.go`. `prod` exige `TRUSTED_PROXY_CIDRS`, `SMTP_HOST` e `SMTP_USERNAME`; sem eles o `serve` recusa subir. |
| `APP_ADDR` | `:8120` | não | A imagem já define `:8120` (`deploy/Containerfile`). O `healthcheck` lê só esta variável. |
| `APP_ORIGIN` | `https://agendaclubber.magalz.space` | não | Obrigatória. Sem barra final nem caminho. É comparada com o cabeçalho `Origin` de todo POST e entra nos links dos e-mails (`config.go`, `AGENTS.md`). |
| `APP_TZ` | `America/Fortaleza` | não | Zona IANA; o `time/tzdata` vai embutido no binário. |
| `TRUSTED_PROXY_CIDRS` | `172.28.0.0/24` (a sub-rede do compose da seção 4) | não | Obrigatória em `prod`; `/0` é recusada (`config.go`). Só o cabeçalho `CF-Connecting-IP` desses CIDRs é confiável (`internal/web/app.go`). Sem isso todo cliente teria o IP do `cloudflared`. Confirmação na seção 9. |
| `MONGO_URI` | `mongodb://agenda_app:<SENHA_URL_ENCODED>@mongo:27017/agenda?directConnection=true&authSource=agenda` | **sim** | Só `mongodb://`, com `directConnection=true` (checado na partida). `authSource` é o banco onde o usuário do app foi criado (seção 5). Use senha só com `[0-9a-f]` (`openssl rand -hex 24`) para não precisar de percent-encoding. Nunca é impressa nem logada (`config.go`). |
| `MONGO_DB` | `agenda` | não | 1 a 38 letras, dígitos, `_` ou `-`. |
| `SMTP_HOST` | `mail.smtp2go.com` | não | Obrigatória em `prod`. `não validado: conferir no primeiro deploy` o host na conta SMTP2GO. |
| `SMTP_PORT` | `587` (o padrão) | não | STARTTLS obrigatório; `465` seria TLS implícito (`config.go`). |
| `SMTP_USERNAME` | `clubber-lite` | não | Obrigatória em `prod`. |
| `SMTP_PASSWORD` | a senha SMTP do usuário `clubber-lite` | **sim** | Obrigatória sempre que há `SMTP_USERNAME`. Lida literalmente, com espaços (`config.go`). |
| `SMTP_FROM` | `IgnisDev <ignisdev@magalz.space>` (o padrão) | não | Remetente. O domínio `magalz.space` precisa estar verificado no SMTP2GO. |
| `MAIL_DROP_DIR` | vazia (não definir) | não | Só dev. Com `APP_ENV=prod` o app recusa subir se estiver preenchida (`config.go`). |
| `SEED_PASSWORD` | vazia (não definir) | não | Só dev: o `seed-dev` recusa rodar com `APP_ENV=prod`. Não leve esta variável para o `.env` de produção. |
| `MONGO_ROOT_PASSWORD` | senha do usuário `root` do Mongo | **sim** | Não é do app. Vai só em `.env.mongo`, para o healthcheck do Mongo (seção 5). |
| `TUNNEL_TOKEN` | token do Tunnel (seção 7) | **sim** | Não é do app. Vai só em `.env.tunnel`, para o `cloudflared`. |

### 3.2 Conta SMTP2GO (conferir antes do go-live)

- [ ] Cobrança em ordem (cartão válido, sem pendência).
- [ ] E-mail da conta confirmado.
- [ ] Domínio `magalz.space` verificado como remetente (SPF e DKIM publicados). `não validado: conferir no primeiro deploy`.
- [ ] Rastreamento de abertura e de clique **desligado** (os links dos e-mails de confirmação e de redefinição são de uso único; um reescritor de links quebra a leitura e agrega dados).
- [ ] DMARC publicado, com `rua` apontando para uma caixa que o dono lê.
- [ ] Usuário SMTP `clubber-lite` criado, com a senha só no `.env`.

Orçamento: o plano é de **1.000 e-mails por mês**. Os fluxos sem login (cadastro, reenvio de confirmação, esqueci a senha) gastam um orçamento global de **100 e-mails por 24 horas**; ao esgotar, o app loga `anonymous email budget spent` no nível Error (`internal/web/app.go`). Esse log é o sinal para olhar (seção 10).

Exemplo de `.env` do app (valores entre `<>` são placeholders; **não** commite):

```sh
APP_ENV=prod
APP_ADDR=:8120
APP_ORIGIN=https://agendaclubber.magalz.space
APP_TZ=America/Fortaleza
TRUSTED_PROXY_CIDRS=172.28.0.0/24
MONGO_URI=mongodb://agenda_app:<SENHA_HEX_DO_APP>@mongo:27017/agenda?directConnection=true&authSource=agenda
MONGO_DB=agenda
SMTP_HOST=mail.smtp2go.com
SMTP_PORT=587
SMTP_USERNAME=clubber-lite
SMTP_PASSWORD=<SENHA_SMTP2GO>
SMTP_FROM=IgnisDev <ignisdev@magalz.space>
```

`.env.mongo` e `.env.tunnel`:

```sh
# .env.mongo
MONGO_ROOT_PASSWORD=<SENHA_HEX_DO_ROOT>

# .env.tunnel
TUNNEL_TOKEN=<TOKEN_DO_TUNNEL>
```

Conferência do modo: `stat -c '%a %n' ~/agenda/.env ~/agenda/.env.mongo ~/agenda/.env.tunnel` deve mostrar `600` nos três.

## 4. Compose de referência

Derivado de `deploy/compose.dev.yml` e `deploy/Containerfile`. Diferenças em relação ao dev: sem Mailpit; nenhuma porta publicada; Mongo com autenticação e keyFile; `cloudflared` na stack; rede com sub-rede fixa (para `TRUSTED_PROXY_CIDRS`); `stop_grace_period: 30s` (o app encerra em até 15 s, `shutdownTimeout` em `cmd/agenda/main.go`); o `HEALTHCHECK` vem do compose, porque o Podman gera imagem OCI e ela descarta o `HEALTHCHECK` do `Containerfile` (comentário em `deploy/Containerfile`).

Salve como `~/agenda/compose.prod.yml`. Todos os valores sensíveis são placeholders.

```yaml
# Produção: app, mongo e cloudflared. Nenhuma porta é publicada no host.
# Execute de ~/agenda:  podman compose -f compose.prod.yml up -d
# não validado: conferir no primeiro deploy (nada deste arquivo rodou no host).
name: agenda

services:
  app:
    image: localhost/agenda:prod          # construída na seção 6
    env_file: .env
    read_only: true
    tmpfs:
      - /tmp
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 30s
    healthcheck:
      test: ["CMD", "/app/agenda", "healthcheck"]
      interval: 10s
      timeout: 5s
      retries: 3
      start_period: 10s
    depends_on:
      mongo:
        condition: service_healthy
    networks:
      agenda:
    restart: unless-stopped

  mongo:
    # mongo:8.0 (8.0.38), digest do índice multi-arch: o mesmo de deploy/compose.dev.yml
    image: docker.io/library/mongo@sha256:d97fea17ccb8d004cd137be8dab54d70d0df11be69c9f422aefe4484c8414ab7
    # Usuário "mongodb" da imagem; com usuário não-root o entrypoint não usa gosu.
    user: "999:999"
    # --keyFile liga a autenticação e a autenticação interna do replica set.
    command: ["--replSet", "rs0", "--keyFile", "/etc/mongo/keyfile", "--bind_ip_all", "--wiredTigerCacheSizeGB", "0.25"]
    env_file: .env.mongo
    volumes:
      - mongo-data:/data/db
      - ./secrets/mongo-keyfile:/etc/mongo/keyfile:ro,Z
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    stop_grace_period: 30s
    # Healthy só quando o nó é o primário gravável, autenticado como root.
    # mongosh sai com 0 qualquer que seja a saída, então o teste sai com 1 por conta própria.
    # A senha aparece na lista de processos dentro do container (não no host).
    healthcheck:
      test:
        - CMD-SHELL
        - >-
          mongosh --quiet -u root -p "$$MONGO_ROOT_PASSWORD" --authenticationDatabase admin
          --eval "if (!db.hello().isWritablePrimary) quit(1)"
      interval: 10s
      timeout: 10s
      retries: 30
      start_period: 20s
    networks:
      agenda:
    restart: unless-stopped

  cloudflared:
    # Fixe versão e digest (arm64 está no índice multi-arch): <VERSAO>@sha256:<DIGEST>
    image: docker.io/cloudflare/cloudflared:<VERSAO>@sha256:<DIGEST>
    command: ["tunnel", "--no-autoupdate", "run"]
    env_file: .env.tunnel                 # TUNNEL_TOKEN
    read_only: true
    cap_drop:
      - ALL
    security_opt:
      - no-new-privileges:true
    depends_on:
      app:
        condition: service_healthy
    networks:
      agenda:
        ipv4_address: 172.28.0.10
    restart: unless-stopped

networks:
  agenda:
    # Sub-rede fixa: TRUSTED_PROXY_CIDRS=172.28.0.0/24 a cobre (e cobre o cloudflared, 172.28.0.10).
    ipam:
      config:
        - subnet: 172.28.0.0/24

volumes:
  mongo-data: {}
```

Notas:

- O `command` do Mongo é o do dev mais `--keyFile`. No dev o replica set é iniciado pelo healthcheck; **aqui não**: com autenticação isso é um passo manual, único (seção 5).
- O `cloudflared` usa o token do Tunnel: a rota (`app:8120`) é configurada no painel Cloudflare (seção 7), não neste arquivo.
- O `app` roda como `nonroot` da imagem distroless, sem shell. Comandos do binário vão por `podman compose -f compose.prod.yml exec app /app/agenda <comando>`.
- `Z` no bind do keyFile é para hosts com SELinux; se o host não usa, o rótulo é ignorado. `não validado: conferir no primeiro deploy`.
- Os arquivos de configuração do backup e do restore (`secrets/mongo-backup.yml` e `secrets/mongo-restore.yml`) **não** estão neste compose: eles são criados e montados no serviço `mongo` quando o backup é configurado ([`production-operations.md`](production-operations.md), seção 2.2).

## 5. MongoDB

O Mongo com `--keyFile` só aceita conexões autenticadas, exceto a "exceção de localhost": enquanto não existe usuário, o shell **dentro do container** pode criar o primeiro. Por isso a primeira subida sobe **só o Mongo** (o `app` depende do healthcheck autenticado e ainda não teria usuário).

### 5.1 keyFile

```sh
cd ~/agenda
mkdir -p secrets
openssl rand -base64 756 > secrets/mongo-keyfile
# O container lê como o usuário 999. Em Podman rootless o dono precisa ser mapeado:
chmod 0400 secrets/mongo-keyfile   # antes do chown: depois dele o arquivo deixa de ser seu
podman unshare chown 999:999 secrets/mongo-keyfile
```

`não validado: conferir no primeiro deploy`: o `mongod` recusa um keyFile com permissão ampla ou de dono errado; se o Mongo cair na partida com erro de keyFile, o log diz qual dos dois é.

### 5.2 Primeira subida e `rs.initiate`

```sh
podman compose -f compose.prod.yml up -d mongo
# O healthcheck ainda falha (sem root e sem réplica): é esperado.
podman compose -f compose.prod.yml exec mongo mongosh --quiet --eval \
  "rs.initiate({_id: 'rs0', members: [{_id: 0, host: 'mongo:27017'}]})"
```

`não validado: conferir no primeiro deploy`. O `host` é `mongo:27017` (o nome do serviço), não `localhost`. Espere o nó virar primário: `rs.status().myState` igual a `1`.

### 5.3 Usuários

Crie o `root` na exceção de localhost e, autenticado como ele, o usuário do app. Nenhuma senha vai em argumento de linha de comando do host: a do `root` vem do ambiente do container (`.env.mongo`) e a do app é digitada no prompt do `mongosh`.

```sh
podman compose -f compose.prod.yml exec mongo mongosh --quiet --eval '
  db.getSiblingDB("admin").createUser({
    user: "root", pwd: process.env.MONGO_ROOT_PASSWORD, roles: ["root"]
  })'

# Shell interativo: o mongosh pede a senha do root (a de .env.mongo).
podman compose -f compose.prod.yml exec mongo mongosh -u root --authenticationDatabase admin
```

No prompt do `mongosh`, digite (ele pede a senha do app, que deve ser a mesma `<SENHA_HEX_DO_APP>` do `MONGO_URI`) e saia com `exit`:

```js
db.getSiblingDB("agenda").createUser({
  user: "agenda_app", pwd: passwordPrompt(),
  roles: [{role: "readWrite", db: "agenda"}, {role: "dbAdmin", db: "agenda"}]
})
```

`não validado: conferir no primeiro deploy`.

**Por que `readWrite` e `dbAdmin`.** O `readWrite` cobre os dados. O `dbAdmin` é necessário porque, a cada partida, o app executa `EnsureSchema`, que roda `collMod` (validadores de esquema) e cria índices (`internal/store/mongostore/schema.go`, `cmd/agenda/main.go` em `openStore`). Sem `dbAdmin` a partida falha com `cannot create the database schema`. O usuário do app **não** recebe `root` nem papel em outro banco.

### 5.4 Healthcheck com credenciais

Já está no compose: usa `MONGO_ROOT_PASSWORD` de `.env.mongo`. Confirme:

```sh
podman compose -f compose.prod.yml ps          # mongo deve aparecer como healthy
podman compose -f compose.prod.yml exec mongo sh -c \
  'mongosh --quiet -u root -p "$MONGO_ROOT_PASSWORD" --authenticationDatabase admin --eval "rs.status().ok"'
```

O Mongo não publica porta. Confirme no host: `ss -ltn | grep 27017` não deve mostrar nada.

## 6. Build da imagem arm64 e primeiro start

A imagem é Go puro, sem CGO (`deploy/Containerfile`); no host ARM64 o build já gera `arm64` (`TARGETARCH`). O estágio de build roda na arquitetura do host e compila para o alvo.

```sh
cd ~/agenda-src
git fetch --tags && git checkout <REVISAO_ANOTADA>
REV=$(git rev-parse --short HEAD)
podman build --format docker -f deploy/Containerfile -t "localhost/agenda:$REV" .
podman tag "localhost/agenda:$REV" localhost/agenda:prod
podman image inspect localhost/agenda:prod --format '{{.Architecture}}'   # arm64
```

`não validado: conferir no primeiro deploy`. `--format docker` mantém o `HEALTHCHECK` da imagem como segunda rede de segurança; o compose já define o seu. Guarde a tag `:$REV`: o rollback usa as tags anteriores (ver [`production-operations.md`](production-operations.md)).

Primeiro start do app (com o Mongo já pronto, seção 5). O `cloudflared` só sobe na seção 7.1, quando o token do Tunnel existir; antes disso ele ficaria reiniciando sem token.

```sh
cd ~/agenda
podman compose -f compose.prod.yml up -d mongo app
podman compose -f compose.prod.yml ps               # mongo e app: healthy / running
podman compose -f compose.prod.yml logs app | head -20
```

Nos logs do app (JSON em produção, `newLogger` em `cmd/agenda/main.go`) devem aparecer, nesta ordem, `database ready` e `starting` com `"env":"prod"` e a origem. O app aplica o esquema sozinho na partida; `podman compose -f compose.prod.yml exec app /app/agenda migrate` faz o mesmo sob demanda e é seguro repetir (`cmd/agenda/main.go`).

Falhas conhecidas da partida (o app sai com código 1 e a mensagem nomeia a variável, sem o valor):

| Mensagem | Causa |
|---|---|
| `TRUSTED_PROXY_CIDRS: required with APP_ENV=prod` | variável vazia |
| `MONGO_URI: must carry directConnection=true` | faltou a opção na URI |
| `SMTP_HOST: required with APP_ENV=prod` / `SMTP_USERNAME: ...` | SMTP incompleto |
| `SMTP_PORT: must be a number from 1 to 65535` | `SMTP_PORT` não numérica ou fora de 1 a 65535 (a mensagem sai como `agenda: ...`, antes do log estruturado; `internal/config/config.go`) |
| `mail sender failed` com `mail: the SMTP username needs a password` no campo `err` | `SMTP_USERNAME` sem `SMTP_PASSWORD`; o erro vem antes de abrir o banco (`cmd/agenda/main.go`, `internal/mail/smtp.go`) |
| `database failed` com `cannot reach the MongoDB server` no campo `err` | host, usuário, senha ou `authSource` errados na `MONGO_URI` (o ping falha, `internal/store/mongostore/store.go`) |
| `database failed` com `cannot create the database schema` no campo `err` | o usuário do app não tem o papel `dbAdmin` (`cmd/agenda/main.go`, seção 5.3) |

## 7. Cloudflare

Tudo no painel; `não validado: conferir no primeiro deploy` cada passo e cada nome de menu (o painel muda).

### 7.1 Tunnel

1. Zero Trust, Networks, Tunnels: criar um Tunnel do tipo `cloudflared`. Copie o token para `TUNNEL_TOKEN` em `.env.tunnel` (modo 0600) e suba o serviço: `podman compose -f compose.prod.yml up -d cloudflared` (`não validado: conferir no primeiro deploy`; o serviço ainda não existia, então o `env_file` é lido na criação e não precisa de `--force-recreate`; se o token mudar depois, aí sim recrie o serviço).
2. Public hostname: `agendaclubber.magalz.space`, serviço **`http://app:8120`** (HTTP simples: o TLS termina na borda e o trecho é interno ao compose).
3. Confirme o tunnel como `Healthy` no painel e `curl -sS -o /dev/null -w '%{http_code}\n' https://agendaclubber.magalz.space/healthz` devolvendo `200`.

### 7.2 Access somente em `/admin`

Zero Trust, Access, Applications: uma aplicação self-hosted para `agendaclubber.magalz.space` com **dois** caminhos: `/admin` e `/admin/*`. O resto do site **não** passa pelo Access (cadastro e login são abertos a qualquer pessoa; só a aprovação dá acesso ao app). Política: permitir só o e-mail do operador (código por e-mail). O Access é uma segunda barreira: o app já exige login e o papel de Admin em `/admin` (`internal/web/app.go`).

Confirmação: um navegador sem sessão do Access abrindo `/admin` cai na tela do Access; abrindo `/calendario`, não.

### 7.3 Rate limit no POST de `/entrar`, `/cadastro` e `/senha/esqueci`

Segurança, WAF, Regras de limite de taxa: uma regra para `http.request.method eq "POST"` e `http.request.uri.path in {"/entrar" "/cadastro" "/senha/esqueci"}`, contando por IP. O plano gratuito limita o número de regras, o período e a duração do bloqueio; `não validado: conferir no primeiro deploy` o que o plano da conta permite e ajuste o valor ao que ele aceita.

Essa regra complementa, não substitui, os limites do app: os do app vivem na memória e zeram a cada reinício (`internal/web/app.go`): login 10 por minuto por cliente, cadastro e esqueci a senha 5 por hora por cliente e por hash de e-mail.

### 7.4 HTTPS na borda e HSTS

Ligue **Always Use HTTPS** (SSL/TLS, Edge Certificates): o teste de fumaça (seção 9) espera que `http://` redirecione para `https://`, e o redirecionamento vem dessa opção da borda, não do app.

O app **não** envia `Strict-Transport-Security` (nenhum trecho de `internal/web` o define); ele vem da borda: SSL/TLS, Edge Certificates, HSTS. Comece com `max-age` de 6 meses, **sem** `includeSubDomains` e **sem** preload: `magalz.space` hospeda outros serviços, e HSTS com subdomínios os forçaria a HTTPS. `não validado: conferir no primeiro deploy`: `curl -sS -D - -o /dev/null https://agendaclubber.magalz.space/entrar | grep -i strict-transport`. Use um GET que imprime os cabeçalhos (`-D -`), não `curl -I`: o `-I` envia um HEAD, e as rotas do app só registram `GET` e `POST`, então o HEAD responde `404` (só `/static/*` aceita HEAD).

## 8. Primeiro Admin

O `create-admin` lê a senha da **primeira linha do stdin** (nunca por argumento) e usa só as variáveis do Mongo (`cmd/agenda/admin.go`). A conta nasce ativa, com a senha já na política do app (8 a 128 caracteres, com letra maiúscula, minúscula, dígito e símbolo, e diferente do e-mail e da parte local dele; `internal/auth/password.go`, `CheckPolicy`). O app é distroless: o comando roda dentro do container, com `-T` para o stdin sem TTY.

```sh
cd ~/agenda
read -rs ADMIN_PASSWORD
printf '%s\n' "$ADMIN_PASSWORD" | podman compose -f compose.prod.yml exec -T app \
  /app/agenda create-admin --name "<NOME>" --email "<EMAIL>" --phone "<SO_DIGITOS>"
unset ADMIN_PASSWORD
```

`não validado: conferir no primeiro deploy`. O `printf` é um embutido do shell: a senha não entra na lista de processos. Limpe o histórico se digitou a senha em claro. Erros do comando: `this email already has an account` (já existe) e `cannot create the account`.

Depois: entre pelo navegador (já passando pelo Access de `/admin`), troque a senha se quiser e guarde-a no gerenciador de senhas. A senha vence a cada 90 dias e o aviso sai por e-mail nos últimos 7 (política do app, `web/templates/pages/app/senha-trocar.html` e `web/templates/partials/legal-privacidade.html`).

## 9. Teste de fumaça

Faça na ordem, de um computador fora da VM. Marque cada item.

- [ ] `https://agendaclubber.magalz.space/healthz` responde `200` com `ok`.
- [ ] O cadeado do navegador mostra certificado válido; `http://` redireciona para `https://` (borda).
- [ ] Cabeçalhos: `curl -sS -D - -o /dev/null https://agendaclubber.magalz.space/entrar` (um GET que imprime os cabeçalhos; `curl -I` é um HEAD e responde `404`) mostra `Content-Security-Policy` (política do `AGENTS.md`, sem `unsafe-inline`) e `Strict-Transport-Security` (da borda, seção 7.4).
- [ ] **`ip` dos logs.** De dois clientes com IPs públicos diferentes (o computador e um celular fora do Wi-Fi), abra `/entrar` e confira em `podman compose -f compose.prod.yml logs app | tail`: o campo `ip` de cada linha `request` é o IP **do cliente** e **varia** entre os dois, e não o `172.28.0.10` do `cloudflared`. Se aparecer sempre o IP do `cloudflared`, o `TRUSTED_PROXY_CIDRS` não cobre o peer ou o cabeçalho não chega (seção 3).
- [ ] Login do Admin criado na seção 8 funciona; `/admin` pede o Access e depois abre.
- [ ] **Páginas legais.** `/privacidade` e `/termos` respondem `200` num navegador sem sessão, sem redirecionar para `/entrar` (rotas públicas em `internal/web/routes_legal.go`).
- [ ] **E-mail real.** Cadastre uma conta de teste com um e-mail seu; o e-mail de confirmação chega (caixa de entrada, não spam) e o link abre `https://agendaclubber.magalz.space/confirmar...`. Clique no botão de confirmar: a conta fica pendente de aprovação. Aprove-a em `/admin` e confira que o e-mail de decisão chega.
- [ ] **Login da conta de teste.** Depois da aprovação, entre em `/entrar` com a conta de teste (numa janela sem a sessão do Admin): o login funciona e o calendário abre.
- [ ] Os links dos e-mails levam a `APP_ORIGIN`, sem passar por domínio de rastreamento do SMTP2GO.
- [ ] Um POST com `Origin` diferente é recusado: `curl -s -o /dev/null -w '%{http_code}\n' -X POST -H 'Origin: https://exemplo.invalid' https://agendaclubber.magalz.space/entrar` devolve `403`.
- [ ] `https://agendaclubber.magalz.space/healthz/` (barra final) devolve `404` (decisão do projeto, `internal/web/app.go`).
- [ ] Exclua a conta de teste (procedimento em [`production-operations.md`](production-operations.md)).

`não validado: conferir no primeiro deploy` todos os itens.

## 10. Logs e o que vigiar

O app loga em JSON, um registro por requisição (`method`, `path` sem query, `status`, `duration_ms`, `ip`) e nunca senhas, tokens, cookies, corpos nem credenciais SMTP (`internal/web/app.go`, `AGENTS.md`). O aviso de privacidade promete **90 dias** de retenção para os registros de acesso com endereço IP (`web/templates/partials/legal-privacidade.html`): a retenção real tem que ser **de no máximo 90 dias** e deve cobrir os 90 dias, sem apagar antes por falta de espaço.

**Retenção.** Sugestão: usar o driver `journald` do Podman (`log_driver = "journald"` em `containers.conf`), com o journal persistente (`/var/log/journal` existente) e, em `journald.conf`, `MaxRetentionSec=90day` e um `SystemMaxUse` grande o bastante para guardar 90 dias (se o limite de tamanho for atingido antes, o journald apaga o mais antigo e a promessa de 90 dias deixa de ser cumprida). Em Podman rootless, `não validado: conferir no primeiro deploy` que os registros do usuário vão para o journal persistente. Alternativa: `k8s-file` com rotação por tamanho e uma rotina que apaga o que tem mais de 90 dias. Confira depois de um dia: `journalctl CONTAINER_NAME=agenda_app_1 --since '1 hour ago'` (o nome do container depende do provedor de compose).

**O que vigiar** (mensagens exatas do código; `cmd/agenda/main.go`, `internal/web/app.go`):

| Registro | Nível | Significa |
|---|---|---|
| `anonymous email budget spent` | Error | O orçamento de 100 e-mails por dia dos fluxos sem login acabou: possível abuso; olhe os `request` de `/cadastro`, `/senha/esqueci` e `/confirmar/reenviar` e o limite do mês (1.000). |
| `email sending disabled: no SMTP_HOST or MAIL_DROP_DIR` | Warn | Não deve ocorrer em `prod` (a configuração recusa). Se ocorrer, ninguém recebe e-mail. |
| `database failed`, `listen failed`, `shutdown failed`, `background jobs did not stop in time` | Error | Partida ou encerramento com problema. |
| `mail: send failed, giving up` (campo `gave_up` = `true`; `internal/mail/worker.go`) | Error | Um e-mail foi descartado depois da última tentativa: a pessoa não recebeu a confirmação ou a redefinição. Confira o SMTP2GO (credenciais, cobrança, limite de envio) e avise a pessoa afetada. |
| `panic recovered`, `job panicked` | Error | Bug: guarde o `stack` e o `panic_type` e abra um cartão. O log traz o tipo do valor do pânico, nunca o valor. |
| `daily: password reminders failed`, `daily: unconfirmed signups failed`, `cleanup: ... failed` | Error | Job diário ou limpeza falhando; repetido por dias, investigue. |
| `request` com `status` 5xx ou com muitos 4xx seguidos | Info | Erro do app ou limite de taxa disparando. |
| `daily: password reminders sent`, `daily: unconfirmed signups purged` | Info | Jobs diários rodando (os dois rodam na partida e a cada 24 h). |

Um olhar diário rápido, enquanto o site é novo: `podman compose -f compose.prod.yml logs --since 24h app | grep -E '"level":"(ERROR|WARN)"'` (`não validado: conferir no primeiro deploy`: a opção `--since` depende do provedor de compose; sem ela, use `journalctl`).

## 11. Checklist final de go-live

Marque só o que foi conferido de fato; o que ficou sem conferir vai para o relatório, não é assumido.

**Infraestrutura**
- [ ] Nenhuma porta publicada no host além de SSH; `ss -ltn` não mostra 8120 nem 27017.
- [ ] `.env`, `.env.mongo`, `.env.tunnel` em modo `0600`, fora do Git; keyFile em `0400`.
- [ ] Imagens do Mongo e do `cloudflared` fixadas por digest; imagem do app com tag da revisão.
- [ ] `podman compose ps`: `app`, `mongo` (healthy) e `cloudflared` no ar; o reinício automático após reboot foi testado ou está registrado como não testado.
- [ ] **Uma** instância do app (`podman compose ps` mostra um único `app`).

**Aplicação**
- [ ] `APP_ENV=prod`, `APP_ORIGIN` correto, `MAIL_DROP_DIR` e `SEED_PASSWORD` ausentes.
- [ ] `TRUSTED_PROXY_CIDRS` confirmado pelo campo `ip` variando entre dois clientes (seção 9).
- [ ] Primeiro Admin criado e a senha guardada fora do repositório.

**Cloudflare**
- [ ] Tunnel `Healthy`, rota para `http://app:8120`.
- [ ] Access só em `/admin` e `/admin/*`, com política do operador.
- [ ] Regra de rate limit no POST de `/entrar`, `/cadastro` e `/senha/esqueci`.
- [ ] HSTS ligado na borda, sem `includeSubDomains`.

**E-mail**
- [ ] Os cinco itens do SMTP2GO (seção 3.2) conferidos; e-mail de teste entregue.

**Operação**
- [ ] Retenção de logs de 90 dias configurada e verificada (seção 10).
- [ ] Backup feito **e restaurado em um banco de teste** conforme [`production-operations.md`](production-operations.md) antes de abrir o site.
- [ ] O operador sabe onde estão o rollback e a exclusão de conta ([`production-operations.md`](production-operations.md)).
- [ ] Teste de fumaça (seção 9) concluído sem pendência; a conta de teste foi excluída.
- [ ] Os itens `não validado` encontrados neste runbook foram corrigidos aqui, no mesmo dia.
