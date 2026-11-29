# Operação em produção (dia 2): backup, restore, atualização, reversão e exclusão de conta

Documento para o operador único do Agenda Clubber Lite. Está em português do Brasil por decisão do PO; comandos, nomes de campos e de coleções ficam como no código.

> **Aviso: nada aqui foi executado.** Ainda não existe banco de produção. Os nomes de campos, coleções e comportamentos da aplicação foram lidos no código desta revisão (os arquivos aparecem entre parênteses). Os comandos de `mongodump`, `mongorestore`, `mongosh`, `podman`, `systemd`, `rsync` e `ssh` **não foram executados**: cada um que não pude validar está marcado com `não validado: conferir no primeiro deploy`. Quem rodar um deles pela primeira vez confere o resultado e corrige este texto.

## 1. O que este documento cobre

Cobre o que acontece depois do primeiro deploy: copiar o banco, restaurar, atualizar a aplicação, voltar atrás, apagar uma conta a pedido, reenviar e-mails que o sistema desistiu de enviar e trocar segredos.

O **primeiro deploy** (ambiente, compose, MongoDB com autenticação, Cloudflare, primeiro Admin, teste de fumaça) está em [production-runbook.md](production-runbook.md). Não é repetido aqui; os passos abaixo partem do ambiente que ele descreve.

Alvo (decidido):

- uma VM ARM64 da OCI no Brasil, Podman Compose, uma instância da aplicação;
- MongoDB como replica set de um nó, com autenticação, só na rede do compose (nenhuma porta publicada);
- imagem da aplicação construída na própria VM a partir deste repositório (`deploy/Containerfile`). A imagem não tem shell (base `distroless`): comandos da aplicação rodam com `podman compose -f compose.prod.yml exec app /app/agenda <comando>`.

Convenções do texto: `<assim>` é um valor que você troca; o nome do banco é `<banco>` (variável `MONGO_DB`, padrão `agenda`, `internal/config`).

Nomes que vêm do runbook (se o primeiro deploy usou outros, valem os do servidor):

| Aqui | No runbook |
|---|---|
| `<pasta-do-compose>` | `~/agenda`, onde ficam `compose.prod.yml`, `.env`, `.env.mongo` e `.env.tunnel` (seção 2) |
| `<pasta-de-segredos>` | `~/agenda/secrets` (a do keyFile, seção 5.1) |
| `<pasta-do-repositorio>` | `~/agenda-src` (seção 2) |
| `<usuario-admin-do-mongo>` | `root`, criado no banco `admin`; a senha está em `.env.mongo` (seção 5.3) |
| `<usuario-da-aplicacao>` | `agenda_app`, criado no próprio banco da aplicação (seção 5.3) |
| imagem em uso | `localhost/agenda:prod` (seção 6) |

Todo `podman compose` deste texto roda de `<pasta-do-compose>` e leva `-f compose.prod.yml`, como no runbook: sem o `-f`, o Podman Compose não acha o arquivo.

## 2. Backup

### 2.1 Decisões do dono (2026-11-28)

- **Semanal**, na própria VM, em **duas cópias**: a mais nova é a "primária" e a anterior é a "secundária". A cada semana o dump novo vira primário, o primário antigo vira secundário e o secundário antigo é apagado.
- Além disso, as duas cópias são **replicadas para um servidor físico do dono, também no Brasil**, mantendo as mesmas duas cópias lá.
- O aviso de privacidade promete que dados apagados saem dos backups em **até 14 dias** (veja 2.7).

Risco registrado: as cópias da VM ficam na mesma máquina do banco; perder a VM perde essas cópias. A réplica no servidor do dono é o que cobre esse caso. Se a réplica não estiver funcionando, o risco existe e deve ser dito ao dono.

### 2.2 Como o dump é feito

`mongodump` do **replica set inteiro** com `--oplog`: o dump registra também as operações que ocorreram enquanto ele rodava, e o `mongorestore --oplogReplay` as aplica no fim. Sem isso, o dump de um banco que recebe escritas pode ficar com coleções de instantes diferentes (um usuário apagado numa coleção e ainda presente em outra). `--oplog` só funciona sem `--db`, por isso o dump é da instância toda; o restore filtra o banco da aplicação com `--nsInclude` (veja a seção 3). O usuário de backup precisa do papel `backup` no banco `admin`.

Regras do comando:

- roda **dentro do contêiner `mongo`** (que já tem `mongodump`), com `exec -T` e o dump em fluxo (`--archive` sem nome vai para a saída padrão) comprimido por `gzip` no host. Assim `gzip -t` consegue verificar o arquivo;
- as credenciais vêm de um **arquivo de configuração** (`--config`, YAML com a chave `uri:`), nunca na linha de comando: argumentos aparecem em `ps` e no histórico. O arquivo fica no host com permissão `0400`, montado somente leitura no contêiner `mongo` (no caminho `/run/secrets/mongo-backup.yml` neste texto).

Arquivo `<pasta-de-segredos>/mongo-backup.yml` (a senha é a do usuário de backup, nunca escrita neste repositório):

```yaml
uri: mongodb://<usuario-backup>:<senha-url-encoded>@localhost:27017/?authSource=admin&directConnection=true
```

**O compose do runbook não monta este arquivo nem o de restore (seção 3.1): acrescente os dois.** Crie os dois arquivos antes (um bind de arquivo que não existe falha ou vira pasta), com o mesmo dono e modo do keyFile, porque o contêiner `mongo` lê como o usuário 999 (runbook, seção 5.1). `não validado: conferir no primeiro deploy`:

```bash
cd <pasta-do-compose>
# depois de escrever os dois arquivos no editor:
chmod 0400 secrets/mongo-backup.yml secrets/mongo-restore.yml   # antes do chown: depois dele o arquivo deixa de ser seu
podman unshare chown 999:999 secrets/mongo-backup.yml secrets/mongo-restore.yml
```

Em `compose.prod.yml`, na lista `volumes` do serviço `mongo`:

```yaml
      - ./secrets/mongo-backup.yml:/run/secrets/mongo-backup.yml:ro,Z
      - ./secrets/mongo-restore.yml:/run/secrets/mongo-restore.yml:ro,Z
```

Recrie o contêiner para os volumes valerem: `podman compose -f compose.prod.yml up -d mongo`. O banco reinicia e a aplicação fica alguns segundos sem ele; confira depois `podman compose -f compose.prod.yml ps` (os dois `healthy`). Para editar um desses arquivos mais tarde, use `podman unshare` (o dono é o usuário do contêiner) e recrie o `mongo` se o editor trocar o arquivo por outro: o contêiner continua vendo o antigo.

Criar o usuário (uma vez, interativo; a senha é pedida pelo `passwordPrompt()` e não aparece na linha de comando). `não validado: conferir no primeiro deploy`:

```bash
podman compose -f compose.prod.yml exec mongo mongosh --host localhost -u <usuario-admin-do-mongo> --authenticationDatabase admin -p
```

```js
db.getSiblingDB('admin').createUser({
  user: '<usuario-backup>',
  pwd: passwordPrompt(),
  roles: [{ role: 'backup', db: 'admin' }]
})
```

### 2.3 Onde ficam os arquivos e com que permissão

| Caminho | Conteúdo | Permissão |
|---|---|---|
| `<pasta-de-backup>/` (por exemplo `/home/<usuario-deploy>/backups/agenda`) | só os dois arquivos abaixo e o temporário `.novo` | diretório `0700`, dono do usuário de deploy |
| `<pasta-de-backup>/primaria.archive.gz` | dump mais recente | `0600` |
| `<pasta-de-backup>/secundaria.archive.gz` | dump anterior | `0600` |
| `<pasta-de-pre-upgrade>/` (fora de `<pasta-de-backup>`) | dumps de antes de cada atualização (seção 4) | `0700` / `0600` |

O dump contém e-mails, telefones e hashes de senha (e, por ser do servidor inteiro com `--oplog`, também `admin.system.users`, as credenciais SCRAM dos usuários do MongoDB): por isso `umask 077`, diretório `0700` e nada disso em repositório, chat ou ticket.

### 2.4 Script de backup e rotação

Salve como `<pasta-do-compose>/agenda-backup.sh` (`chmod 0750`). Sem argumento, faz a rotação semanal; com um caminho, só grava o dump nele (usado antes de atualizar). `não validado: conferir no primeiro deploy`.

```bash
#!/usr/bin/env bash
# Backup do banco do Agenda Clubber Lite. Uso:
#   agenda-backup.sh                  rotação semanal em <pasta-de-backup>
#   agenda-backup.sh <arquivo.gz>     um dump avulso (antes de uma atualização)
set -euo pipefail
umask 077

COMPOSE_DIR="<pasta-do-compose>"
BACKUP_DIR="<pasta-de-backup>"
CONFIG_NO_CONTEINER="/run/secrets/mongo-backup.yml"

dump() { # dump <destino>
  # $1 é um caminho absoluto: o cd abaixo mudaria o destino de um caminho relativo
  cd "$COMPOSE_DIR"
  podman compose -f compose.prod.yml exec -T mongo mongodump \
      --config="$CONFIG_NO_CONTEINER" --archive --oplog | gzip > "$1"
  # um dump truncado não pode virar a cópia primária (o pipefail pega o mongodump que falha)
  gzip -t "$1"
}

if [ "$#" -eq 1 ]; then
  dump "$1"
  exit 0
fi

mkdir -p "$BACKUP_DIR"
chmod 0700 "$BACKUP_DIR"
novo="$BACKUP_DIR/primaria.archive.gz.novo"
# a secundária antiga sai ANTES do dump novo: é o que faz o dado apagado
# deixar a VM em 14 dias (veja 2.7). Durante o dump só a primária existe.
rm -f "$BACKUP_DIR/secundaria.archive.gz" "$novo"
dump "$novo"

# só depois de o dump novo estar bom a primária vira secundária
if [ -f "$BACKUP_DIR/primaria.archive.gz" ]; then
  mv -f "$BACKUP_DIR/primaria.archive.gz" "$BACKUP_DIR/secundaria.archive.gz"
fi
mv -f "$novo" "$BACKUP_DIR/primaria.archive.gz"
echo "backup ok: $(date -u +%FT%TZ)"
```

Se o dump falha, a primária fica como estava e a secundária já foi apagada (o `set -e` interrompe antes dos `mv`): até o próximo backup bom existe **uma só cópia** na VM (e a da réplica). É o preço de cumprir os 14 dias (veja 2.7). O timer abaixo registra a falha no journal, e o operador confere o resultado na segunda-feira e refaz o backup à mão se preciso.

### 2.5 Agendamento semanal (systemd, usuário de deploy)

Escolha: **timer do systemd em modo usuário**, porque `Persistent=true` roda uma execução perdida (VM desligada no domingo) assim que a máquina volta, o que ajuda a cumprir os 14 dias. O Podman rootless já roda nesse usuário.

`~/.config/systemd/user/agenda-backup.service`:

```ini
[Unit]
Description=Backup semanal do banco do Agenda Clubber Lite

[Service]
Type=oneshot
ExecStart=<pasta-do-compose>/agenda-backup.sh
TimeoutStartSec=30min
```

`~/.config/systemd/user/agenda-backup.timer`:

```ini
[Unit]
Description=Backup semanal do banco (domingo, 03:00)

[Timer]
OnCalendar=Sun *-*-* 03:00:00
Persistent=true

[Install]
WantedBy=timers.target
```

Ativar (uma vez; `loginctl enable-linger` faz o timer rodar sem o usuário logado). `não validado: conferir no primeiro deploy`:

```bash
loginctl enable-linger <usuario-deploy>
systemctl --user daemon-reload
systemctl --user enable --now agenda-backup.timer
systemctl --user list-timers agenda-backup.timer
```

Ver o resultado da última execução: `journalctl --user -u agenda-backup.service -n 20`.

### 2.6 Réplica no servidor do dono

Forma adotada: o **servidor do dono puxa** as cópias da VM com `rsync` sobre SSH, com uma **chave dedicada**. Puxar (e não empurrar) evita deixar na VM uma credencial que consiga apagar ou sobrescrever a réplica se a VM for comprometida.

Na VM, em `~<usuario-deploy>/.ssh/authorized_keys`, a chave pública do servidor do dono fica **restrita a leitura da pasta de backup** (`rrsync` acompanha o pacote do rsync; o caminho do binário varia por distribuição):

```
restrict,command="/usr/bin/rrsync -ro <pasta-de-backup>" <chave-publica-do-servidor-do-dono>
```

No servidor do dono, a chave privada dedicada fica em arquivo `0600` e a execução é semanal, **logo depois** do backup da VM (a VM roda às 03:00 de domingo; a réplica, às 03:30), por cron ou timer de lá. Se o backup da VM atrasar e ainda gravar o `.novo` às 03:30, o `--exclude` evita copiar um arquivo parcial:

```bash
rsync -a --delete --delay-updates --exclude='*.novo' -e "ssh -i <chave-privada-dedicada> -o IdentitiesOnly=yes" \
  <usuario-deploy>@<host-da-vm>:/ <pasta-da-replica>/
```

(Com `rrsync`, a origem é a raiz da pasta de backup, `:/`.) `--delete` faz a réplica espelhar a VM: o secundário antigo some de lá junto com o da VM, e `--delay-updates` troca os arquivos só no fim da transferência. Na réplica, `<pasta-da-replica>` é `0700` e os arquivos `0600`. `não validado: conferir no primeiro deploy` (chave, `rrsync`, rsync e agendamento).

**A réplica apaga a própria secundária no mesmo instante da VM.** No servidor do dono, uma linha de cron (ou timer) roda **domingo às 03:00**, antes do rsync das 03:30, com o relógio em NTP nas duas máquinas. `não validado: conferir no primeiro deploy`:

```
0 3 * * 0  rm -f <pasta-da-replica>/secundaria.archive.gz
```

Sem isso o `--delete` só tiraria a secundária antiga às 03:30 e depois do dump. Se o dump da VM atrasar (VM desligada, `Persistent=true`), a réplica fica sem a secundária por mais tempo: só perde redundância e não estoura o prazo, desde que o backup da VM rode (se o timer da VM parar, o caso está em "Falhas", na seção 2.7).

Limites: a réplica espelha também um erro (se a VM ficar com a pasta vazia, a réplica esvazia na próxima rodada, e `gzip -t` do script impede só dumps ruins, não pasta vazia). Disco criptografado e acesso físico ao servidor do dono são decisão dele.

### 2.7 Consequência para a promessa de 14 dias

Pior caso: a pessoa é apagada em T, logo depois de o dump W0 (domingo, 03:00) ter lido o banco; W0 a contém.

- **VM:** W0 vira primária, depois secundária, e é apagada **no início** da segunda rodada seguinte, W0 + 14 dias. Como T é posterior ao instante em que W0 leu o banco, o dado sai da VM em até T + 14 dias. Por isso o script apaga a secundária antes do dump novo; se apagasse depois, o prazo estouraria pela duração do dump.
- **Réplica:** o servidor do dono apaga a própria `secundaria.archive.gz` às 03:00 de domingo (2.6), o mesmo instante em que a VM apaga a dela, e só depois puxa o dump novo às 03:30. Logo W0 sai de lá em W0 + 14 dias, antes de T + 14 dias, e **o prazo vale nas duas máquinas**, desde que o cron da réplica rode (confira o `ls -l --time-style=long-iso` de lá).
- **Falhas:** uma rodada que falhou ou um espelhamento que não rodou adia a saída pelo mesmo tempo (e a VM fica com uma só cópia, 2.4): confira as datas dos dois arquivos (`ls -l --time-style=long-iso`) ao atender um pedido de exclusão.
- Dumps avulsos de pré-atualização (seção 4) também contêm o dado e têm o próprio prazo.

## 3. Restore

### 3.1 Restaurar o banco de produção

Use quando o banco foi perdido ou corrompido. **Tudo que mudou depois do dump se perde.** `não validado: conferir no primeiro deploy` (cada comando).

1. Escolha o arquivo: `primaria.archive.gz` (ou o `secundaria`, se a primária estiver ruim). Verifique: `gzip -t <arquivo>`.
2. Pare a aplicação (o banco continua de pé):
   ```bash
   cd <pasta-do-compose>
   podman compose -f compose.prod.yml stop app
   ```
3. Restaure no replica set em execução. O usuário que restaura precisa do papel `restore` (e, para `--oplogReplay`, a documentação do MongoDB pede um papel definido pelo operador com a ação `anyAction` em `anyResource`, porque `restore` não basta; `não validado`: se isso for indesejável, restaure sem `--oplogReplay`, como abaixo; crie o usuário com `restore` e `readWrite`/`dbAdmin` em `<banco>`; a senha vai no arquivo de configuração `/run/secrets/mongo-restore.yml`, mesmo formato do de backup):
   ```bash
   gunzip -c <arquivo> | podman compose -f compose.prod.yml exec -T mongo mongorestore \
       --config=/run/secrets/mongo-restore.yml --archive \
       --nsInclude='<banco>.*' --drop --oplogReplay
   ```
   `--nsInclude` restaura só o banco da aplicação (não mexe nos usuários do `admin`); `--drop` apaga cada coleção antes de recriá-la. A combinação `--nsInclude` + `--oplogReplay` é a parte mais incerta: se o `mongorestore` recusá-la, rode sem `--oplogReplay` (o resultado é consistente até o instante em que o dump começou, não até o fim dele) e anote aqui.
4. Suba a aplicação e acompanhe o log: `podman compose -f compose.prod.yml up -d app` e `podman compose -f compose.prod.yml logs --tail=50 app`. O `EnsureSchema` roda no início (seção 4.2) e recria validadores e índices que faltem.
5. Teste de fumaça (o do runbook): `podman compose -f compose.prod.yml exec app /app/agenda healthcheck` (a porta da aplicação não é publicada; `cmd/agenda/main.go`), entrar com uma conta conhecida, abrir o calendário.

### 3.2 Teste de restore ("drill"): provar que o backup lê, sem tocar a produção

O drill restaura o arquivo num banco com **outro nome** (`<banco>_drill`), confere e apaga. Não para a aplicação nem altera `<banco>`. Nunca omita `--nsFrom`/`--nsTo`: sem eles o restore cairia em cima do banco de produção. Sem `--drop` e sem `--oplogReplay`, de propósito. `não validado: conferir no primeiro deploy`.

```bash
cd <pasta-do-compose>
gunzip -c <pasta-de-backup>/primaria.archive.gz | podman compose -f compose.prod.yml exec -T mongo mongorestore \
    --config=/run/secrets/mongo-restore.yml --archive \
    --nsInclude='<banco>.*' --nsFrom='<banco>.*' --nsTo='<banco>_drill.*'
```

Conferir: compare contagens com a produção. Abra o `mongosh` interativo com o **usuário de restore**, não com o da aplicação: o usuário da aplicação só tem papéis em `<banco>` e receberia `Unauthorized` ao contar ou apagar em `<banco>_drill`. Para o drill, o usuário de restore precisa também de `readWrite` e `dbAdmin` em `<banco>_drill` (`dbAdmin` é o papel que permite o `dropDatabase`); conceda os dois ao criá-lo. A senha é pedida, nunca vai na linha de comando. `não validado: conferir no primeiro deploy`:

```bash
cd <pasta-do-compose>
podman compose -f compose.prod.yml exec mongo mongosh --host localhost -u <usuario-de-restore> --authenticationDatabase admin -p
```

Dentro dele:

```js
const d = db.getSiblingDB('<banco>_drill');
['users','tokens','sessions','collectives','memberships','events','outbox','audit_entries']
  .forEach(c => print(c, d[c].countDocuments({})));
```

As contagens devem ser próximas das da produção na data do dump (as coleções são as de `internal/store/mongostore/docs.go`). Depois apague o banco de teste:

```js
db.getSiblingDB('<banco>_drill').dropDatabase()
```

> **Pendente do primeiro deploy:** este drill **ainda não foi executado**. Fazê-lo é um passo do primeiro deploy, depois do primeiro backup. O operador anota aqui:
>
> - Data do drill: `____-__-__`
> - Revisão da aplicação (`git rev-parse --short HEAD`): `_______`
> - Arquivo usado e resultado das contagens: `__________`

## 4. Atualização

Para cada versão nova. Aqui o dump avulso de antes serve para a reversão (seção 5).

1. **Dump de antes**, fora da rotação semanal (guarde a revisão em uso no nome):
   ```bash
   mkdir -p -m 0700 <pasta-de-pre-upgrade>
   rev_antiga=$(git -C <pasta-do-repositorio> rev-parse --short HEAD)
   <pasta-do-compose>/agenda-backup.sh <pasta-de-pre-upgrade>/antes-de-atualizar-$(date -u +%F)-$rev_antiga.archive.gz
   ```
2. **Guarde a imagem atual** com uma tag (para o rollback):
   ```bash
   podman tag localhost/agenda:prod localhost/agenda:anterior-$rev_antiga
   ```
3. **Traga a revisão nova**, construa e marque como no runbook (seção 6): o compose roda a tag `localhost/agenda:prod`, então é ela que precisa apontar para a imagem nova.
   ```bash
   cd <pasta-do-repositorio>
   git fetch --tags origin && git checkout <revisao-nova>
   REV=$(git rev-parse --short HEAD)
   podman build --format docker -f deploy/Containerfile -t "localhost/agenda:$REV" .
   podman tag "localhost/agenda:$REV" localhost/agenda:prod
   ```
4. **Suba** recriando o contêiner da aplicação, para ele sair da imagem antiga: `cd <pasta-do-compose> && podman compose -f compose.prod.yml up -d --force-recreate app`.
5. **Observe o log** do passo do schema e da subida: `podman compose -f compose.prod.yml logs --tail=100 app`. Erro de `create collection`, `update the validator` ou `create the indexes` aparece aí e a aplicação não sobe (`internal/store/mongostore/schema.go`).
6. **Teste de fumaça** do runbook.
7. Quando a versão nova estiver confirmada, **apague o dump de pré-atualização e a tag**: ele contém dados pessoais e está fora da rotação semanal. O prazo é de **7 dias depois da atualização** (decisão do dono em 2026-11-28); em nenhum caso passe de 14 dias, que é o prazo que o Aviso de Privacidade promete para as cópias de segurança. Se houver um pedido de exclusão no período, apague-o também ou refaça o dump.

Todos os comandos desta seção: `não validado: conferir no primeiro deploy`.

### 4.1 O que a aplicação faz com o schema ao subir

`Store.EnsureSchema` (`internal/store/mongostore/schema.go`) roda a cada início, e é seguro com várias instâncias ao mesmo tempo:

- **cria** cada coleção que não existe, já com o validador `$jsonSchema` (`validationLevel: strict`, `validationAction: error`);
- **substitui** o validador de cada coleção que já existe com `collMod`: é assim que um campo novo chega a um banco antigo;
- **cria** os índices que faltam (`CreateMany`); um índice que já existe fica como está.

### 4.2 Por que o usuário do banco precisa de `dbAdmin`

`readWrite` já permite criar coleções e índices, mas **não** o `collMod`, que o `EnsureSchema` usa para substituir o validador. Por isso o usuário que a aplicação usa (`MONGO_URI`) tem os papéis `readWrite` **e** `dbAdmin` em `<banco>`, e a aplicação não sobe sem eles. Conferir no primeiro deploy se o usuário do runbook tem os dois papéis.

## 5. Reversão (rollback)

Reverter é **a imagem anterior E o dump tirado antes daquela atualização**. A imagem sozinha **não é segura**:

- cada versão da aplicação grava no banco um validador com `additionalProperties: false` (`validator()` em `schema.go`): nenhum campo fora da lista é aceito;
- ao subir, uma imagem **antiga** roda o `EnsureSchema` dela e **reinstala o validador antigo** com `collMod`;
- se a versão nova já tinha gravado documentos com um campo que a antiga não conhece, esses documentos passam a **falhar na validação na próxima atualização** deles (o servidor recusa a escrita), e a aplicação antiga erra em fluxos que antes funcionavam.

Passos (`não validado: conferir no primeiro deploy`). **Perde tudo que foi escrito depois do dump de antes da atualização**; avise o dono antes:

1. Pare a aplicação: `cd <pasta-do-compose> && podman compose -f compose.prod.yml stop app`.
2. Restaure o dump de pré-atualização como em 3.1 (com `--drop`), usando `<pasta-de-pre-upgrade>/antes-de-atualizar-...archive.gz`.
3. Aponte a imagem para a anterior: `podman tag localhost/agenda:anterior-<rev-antiga> localhost/agenda:prod`, e volte o repositório: `git -C <pasta-do-repositorio> checkout <rev-antiga>`.
4. `podman compose -f compose.prod.yml up -d --force-recreate app`, log e teste de fumaça, como na seção 4.
5. Registre o motivo da reversão e a revisão problemática.

## 6. Exclusão de conta a pedido

A pessoa pede por e-mail a `ignisdev@magalz.space`. O app só apaga contas que **nunca foram aprovadas** (rejeitar na fila de `/admin`); uma conta ativa se apaga por este procedimento manual. Um card (**ACL-163**) prevê um botão em `/admin` que vai **substituir** este procedimento; quando ele existir, atualize ou remova esta seção.

### 6.1 Confirmar que o pedido é do dono da conta

O remetente do pedido pode ser forjado e a conta pode ter outro endereço. Antes de qualquer coisa:

1. Ache a conta pelo e-mail **cadastrado** que a pessoa informar (a pessoa pode informar um endereço diferente do remetente).
2. Escreva **para o e-mail cadastrado** (não para o remetente, se forem diferentes) pedindo a confirmação por resposta. Só prossiga com a resposta desse mesmo endereço.
3. Registre fora do repositório quando o pedido chegou e quando foi atendido. Não copie o e-mail nem dados da pessoa para o repositório, tíquete ou chat.

### 6.2 O que olhar antes de apagar

- **Admin?** Não apague a conta com `is_admin: true` por este procedimento.
- **A pessoa é o Master (criadora, `collectives.created_by`) ou o único Administrador de algum coletivo?** A exclusão **limpa** `created_by` do coletivo (que fica sem Master) e remove o vínculo; se ela era o único Administrador (vínculo `role: "owner"`, `status: "approved"`, de conta ativa), o coletivo fica sem ninguém que decida pedidos de entrada ou crie eventos (regras em `internal/approvals/joins.go`: `Demote` recusa deixar o coletivo sem Administrador, `ErrLastOwner`, e o Master nunca é rebaixado, `ErrMaster`). A promoção só existe em `POST /coletivo/<id>/membro/promover` (`internal/web/routes_collective.go`): qualquer Administrador aprovado do coletivo promove um Membro aprovado, de conta ativa, em `/coletivo/<id>`; o Admin **não** promove a partir de `/admin` (`approvals.Promote`, `internal/approvals/joins.go`). Se ela é o único Administrador, peça que **ela promova alguém antes** da exclusão; se não houver quem promover, **avise o dono** da decisão do que fazer com o coletivo e seus eventos (os eventos ficam, com `created_by`/`updated_by` limpos). Um coletivo bloqueado para alteração (`locked`) precisa ser desbloqueado em `/admin` antes, porque `Promote` o recusa (`ErrLocked`).

- **A pessoa criou algum coletivo ainda pendente?** O app, ao rejeitar ou ao purgar uma conta, apaga antes os coletivos pendentes criados por ela (`internal/approvals/accounts.go`, `internal/accounts/profile.go`); o procedimento manual não faz isso, e o coletivo ficaria na fila de `/admin` sem criador e sem vínculo. Liste-os com a consulta abaixo (`pendentes`) e **rejeite cada um em `/admin`**. Atenção à ordem: rejeitar com a conta ainda existente envia e-mail de rejeição à pessoa e grava no histórico uma entrada com o nome dela; se ela não deve receber nada, apague a conta primeiro e rejeite o coletivo depois (o app trata o criador já apagado sem e-mail e sem nome, `internal/approvals/collectives.go`).

A consulta que lista o que a pessoa tem (somente leitura, `não validado: conferir no primeiro deploy`):

```js
const dbx = db.getSiblingDB('<banco>');
const u = dbx.users.findOne({ email: '<e-mail-cadastrado-em-minusculas>' },
                            { name: 1, status: 1, is_admin: 1 });
printjson(u);
if (!u) throw new Error('conta não encontrada: confira o e-mail');
print('pendentes:');
dbx.collectives.find({ created_by: u._id, status: 'pending' }, { name: 1 }).forEach(printjson);
// vínculos dela e, para os de Administrador, quantos outros Administradores aprovados há:
dbx.memberships.find({ user_id: u._id }).forEach(m => {
  const outros = dbx.memberships.countDocuments({
    collective_id: m.collective_id, role: 'owner', status: 'approved', user_id: { $ne: u._id } });
  const c = dbx.collectives.findOne({ _id: m.collective_id }, { name: 1, created_by: 1 });
  print(c.name, m.role, m.status, 'master:', String(c.created_by) === String(u._id), 'outros admins:', outros);
});
```

O e-mail é normalizado em minúsculas (`domain.NormalizeEmail`, `internal/domain/rules.go`). Os `outros admins` contados aqui não olham o status da conta deles; confira que estão `active` (`status` em `users`).

### 6.3 O procedimento (uma transação)

Espelha `Users.Delete` (`internal/store/mongostore/users.go`): apaga o usuário, apaga as sessões, os tokens e os vínculos dele, e remove os campos de referência que apontam para ele em `users`, `collectives`, `memberships` e `events`, tudo numa transação. A conta é procurada **pelo e-mail uma vez**, e daí em diante só o `_id` é usado. Abra o `mongosh` interativo (a senha é pedida, nunca vai na linha de comando) com um usuário com `readWrite` em `<banco>`:

```bash
cd <pasta-do-compose>
podman compose -f compose.prod.yml exec mongo mongosh --host localhost -u <usuario-da-aplicacao> --authenticationDatabase <banco> -p
```

O runbook (seção 5.3) cria o usuário da aplicação no próprio banco dela, por isso `--authenticationDatabase <banco>`. Se no servidor ele foi criado em `admin`, troque por `--authenticationDatabase admin`.

Cole o bloco inteiro de uma vez. `não validado: conferir no primeiro deploy` (a sintaxe de `startSession`/`withTransaction` em `mongosh` inclusive):

```js
const dbName = '<banco>';
const email = '<e-mail-cadastrado-em-minusculas>';

const uid = db.getSiblingDB(dbName).users.findOne({ email: email }, { _id: 1 });
if (!uid) throw new Error('conta nao encontrada');
const id = uid._id;                       // a partir daqui, so o _id

const session = db.getMongo().startSession();
const s = session.getDatabase(dbName);
try {
  session.withTransaction(() => {
    const r = s.users.deleteOne({ _id: id });
    if (r.deletedCount !== 1) throw new Error('usuario nao apagado');
    ['sessions', 'tokens', 'memberships'].forEach(c => s[c].deleteMany({ user_id: id }));
    [['users', 'approved_by'],
     ['collectives', 'created_by'],
     ['collectives', 'approved_by'],
     ['memberships', 'admin_approved_by'],
     ['memberships', 'owner_approved_by'],
     ['events', 'created_by'],
     ['events', 'updated_by']].forEach(([c, f]) => {
      s[c].updateMany({ [f]: id }, { $unset: { [f]: '' } });
    });
  });
} finally {
  session.endSession();
}
```

Confira no final: `db.getSiblingDB('<banco>').users.countDocuments({ email: '<e-mail-cadastrado-em-minusculas>' })` deve dar `0`. Como na aplicação, uma referência vazia é um campo que não existe (por isso `$unset`, não `null`: o validador rejeita `null`).

Opcional (fora de `Users.Delete`): e-mails ainda **não enviados** para o endereço continuariam saindo; para impedir, apague-os: `db.getSiblingDB('<banco>').outbox.deleteMany({ to: '<e-mail>', sent_at: { $exists: false } })` (`não validado: conferir no primeiro deploy`; o campo `sent_at` é omitido enquanto não enviado, `docs.go`).

Responda à pessoa por e-mail confirmando a exclusão e o que permanece (6.4).

### 6.4 O que permanece depois

- **Sem registro de auditoria:** diferente de uma rejeição em `/admin`, este procedimento manual **não grava** entrada no histórico; o registro que você faz fora do repositório (6.1, passo 3) é o único rastro do pedido.
- **Histórico (`audit_entries`):** guarda o **nome e o ID** da pessoa, de propósito. Decisão do produto (`AGENTS.md`: o histórico guarda IDs e nomes, nunca e-mail, e suas referências não são limpas ao apagar usuário). Cada entrada sai sozinha depois de **12 meses** (limpeza horária, `cmd/agenda/main.go`, `auditRetentionMonths`; decisão do PO de 2026-11-28, `ACL-170`). Substituir o nome da pessoa nas entradas quando a conta é apagada ainda não existe: é o card de Backlog `ACL-178`.
- **Fila de e-mails (`outbox`):** mensagens enviadas ou desistidas saem em até **30 dias** (limpeza horária, `cmd/agenda/main.go`, `outboxRetention`).
- **Backups:** até **14 dias** (seção 2.7), na VM e na réplica. Se a pessoa for restaurada de um backup (restore completo), refaça a exclusão logo depois.
- **Registros de acesso:** as linhas com endereço IP que a própria aplicação escreve ficam no journal do servidor por até **90 dias** (runbook, seção 10; a retenção é configuração do servidor, a validar no primeiro deploy). A linha de acesso não diz qual conta fez a requisição, então não há o que apagar por pessoa. O que a Cloudflare registra por conta própria não é controlado daqui.

## 7. E-mails que o sistema desistiu de enviar

O envio (`internal/mail/worker.go`) tenta até 6 vezes (`MaxAttempts`), com esperas de 1 min, 5 min, 30 min, 2 h e 6 h (`RetryDelays`); na última falha a mensagem recebe `gave_up: true` e o motivo fica em `last_error` (primeiros 500 caracteres).

**Ver:**

- no log da aplicação (JSON em produção), uma linha de nível `ERROR`: `mail: send failed, giving up` com `id`, `attempt`, `gave_up` e `error`. Nunca traz destinatário nem conteúdo:
  ```bash
  podman compose -f compose.prod.yml logs app | grep 'giving up'
  ```
- no banco (`mongosh` interativo, usuário da aplicação; `não validado: conferir no primeiro deploy`). Cuidado: `to` e `text` têm dados pessoais e links com token; liste só o necessário:
  ```js
  db.getSiblingDB('<banco>').outbox.find({ gave_up: true },
      { subject: 1, attempts: 1, last_error: 1, created_at: 1 })
  ```

**Recolocar na fila** (o campo `gave_up` volta a `false`, `attempts` a 0, a próxima tentativa para agora, e o lease `claimed_until` é removido; a próxima rodada do envio, a cada 5 s, pega a mensagem). Escolha as mensagens pelo `_id` visto acima, nunca todas às cegas. `não validado: conferir no primeiro deploy`:

```js
db.getSiblingDB('<banco>').outbox.updateMany(
  { _id: { $in: [ObjectId('<id-1>'), ObjectId('<id-2>')] }, gave_up: true },
  { $set: { gave_up: false, attempts: 0, next_attempt_at: new Date() },
    $unset: { claimed_until: '' } })
```

Nomes de campos de `internal/store/mongostore/docs.go` (`outboxDoc`) e `outbox.go` (`Claim`, `MarkFailed`). Corrija a causa da falha (por exemplo a senha do SMTP, seção 9) **antes** de recolocar na fila, senão elas voltam a desistir.

Avisos:

- mensagens desistidas com **mais de 30 dias de criação já foram apagadas** pela limpeza horária (`DeleteFinishedBefore`, que usa `created_at` porque o documento não guarda a hora da última tentativa); não há o que reenviar;
- os links de confirmação de e-mail e de troca de e-mail valem 24 h e o de redefinição de senha 1 h (`accounts.SignupTokenTTL`, `ChangeEmailTokenTTL`, `ResetTokenTTL`): reenviar uma mensagem antiga pode entregar um link já vencido. Nesse caso peça à pessoa que repita a ação no site.

## 8. Banco de desenvolvimento antigo

Só para um banco **de desenvolvimento** criado antes de os campos de bloqueio de conta (`failed_logins`, `locked_until`) serem removidos. Esses campos não existem mais no validador de `users` (`schema.go`, `additionalProperties: false`), então documentos antigos que os carregam falham ao serem atualizados. A produção, criada depois, **não precisa** disto. Rode no `mongosh`, no banco em questão (`não validado: conferir no primeiro deploy`):

```js
db.users.updateMany({}, {$unset: {failed_logins: "", locked_until: ""}})
```

O mesmo vale para as sessões criadas antes de a aplicação parar de registrar o `User-Agent` do navegador (`ACL-164`): elas carregam o campo `user_agent`, que o validador de `sessions` (`additionalProperties: false`) recusa na próxima atualização da sessão. Num banco de desenvolvimento antigo, apague as sessões (todas as pessoas entram de novo); a produção começa sem sessões e **não precisa** disto:

```js
db.sessions.deleteMany({})
```

## 9. Troca de segredos

Nenhum segredo é escrito neste repositório, no histórico do shell, em argumentos de comando ou em chat. Os valores ficam nos três arquivos de ambiente do compose (`.env`, `.env.mongo` e `.env.tunnel`, modo `0600`) e nos arquivos de `<pasta-de-segredos>` (`0400`), como descritos em [production-runbook.md](production-runbook.md). Ao trocar, use um editor para colar o valor. Um contêiner só lê o arquivo de ambiente quando é criado: por isso cada linha abaixo recria o serviço com `--force-recreate`.

| Segredo | Onde vive | Como trocar |
|---|---|---|
| Senha do SMTP2GO (`SMTP_PASSWORD`) | `.env` do compose | gere a nova no painel do SMTP2GO; edite o `.env` no editor; `podman compose -f compose.prod.yml up -d --force-recreate app` (recria o contêiner com o valor novo). Teste provocando um e-mail (por exemplo "esqueci a senha") e veja `mail: message sent` no log. Revogue a senha antiga no painel só depois |
| Senha do usuário da aplicação no MongoDB (dentro de `MONGO_URI`) | `.env` (`MONGO_URI`, que o app nunca imprime) | no `mongosh` como administrador: `db.getSiblingDB('<banco>').changeUserPassword('<usuario-da-aplicacao>', passwordPrompt())` (o runbook cria o usuário nesse banco; se no servidor ele está em `admin`, use `db.getSiblingDB('admin')`); depois edite `MONGO_URI` no `.env` (senha codificada para URL) e `podman compose -f compose.prod.yml up -d --force-recreate app`. A URI precisa continuar com `directConnection=true` |
| Senha do `root` do MongoDB (`MONGO_ROOT_PASSWORD`) | `.env.mongo`, lido pelo teste de saúde do contêiner `mongo` | no `mongosh` como `root`: `db.getSiblingDB('admin').changeUserPassword('root', passwordPrompt())`; **em seguida** ponha o mesmo valor em `.env.mongo` e rode `podman compose -f compose.prod.yml up -d --force-recreate mongo` (o banco reinicia; a aplicação reconecta). Sem esse passo o teste de saúde continua com a senha antiga, o `mongo` fica `unhealthy` e a aplicação, que depende dele, não sobe na próxima partida. Confira com `podman compose -f compose.prod.yml ps` |
| Senha do usuário de backup e do de restore | `<pasta-de-segredos>/mongo-backup.yml` e `mongo-restore.yml` (seção 2.2) | `changeUserPassword` no `admin`, como acima; atualize o arquivo YAML correspondente (ele pertence ao usuário do contêiner: veja o fim da seção 2.2); rode um backup avulso para testar |
| `keyFile` do replica set | `<pasta-de-segredos>/mongo-keyfile`, montado no contêiner `mongo` (`0400`, dono do usuário 999 do contêiner: runbook, seção 5.1) | com um só nó, a troca exige reinício: `podman compose -f compose.prod.yml stop app mongo`, gere o novo e dê a ele o modo e o dono do antigo, com os comandos da seção 5.1 do runbook, substitua o arquivo, `podman compose -f compose.prod.yml up -d`. Confira que o `mongo` sobe e a aplicação conecta |
| Token do Cloudflare Tunnel (`TUNNEL_TOKEN`) | `.env.tunnel` | no painel Zero Trust, gere um novo token para o túnel; atualize o valor em `.env.tunnel`; `podman compose -f compose.prod.yml up -d --force-recreate cloudflared`; confira que o túnel fica "healthy" e o site responde; revogue o antigo |

Todas as linhas desta tabela: `não validado: conferir no primeiro deploy`.

---

Pendentes registrados neste documento para o primeiro deploy: drill de restore (3.2), criação do usuário de backup e do de restore e montagem dos dois arquivos de configuração no contêiner `mongo` (2.2, 3.1), validação das opções do `mongodump`/`mongorestore` (2.2, 3.1), timer e réplica (2.5, 2.6) e a sintaxe do `mongosh` (6.3, 7).
