---
id: BDR-001
title: "Decisões de Produto e Segurança de Domínio do Backlog SecOps"
status: accepted
date: 2026-11-26
superseded_by: null
issues: [ACL-39, ACL-43, ACL-48, ACL-146]
scope: [internal/accounts, internal/web, internal/mail]
---

# BDR-001: Decisões de Produto e Segurança de Domínio do Backlog SecOps

## Contexto de Negócio

Durante a triagem do backlog SecOps do Agenda Clubber Lite (calendário comunitário fechado, com aprovação manual pelo Admin para coletivos e produtoras de festas), três achados exigiram definições explícitas de produto equilibrando mitigação de abuso e experiência de uso:

1. **ACL-39 — Enumeração em duas etapas de nomes de coletivos no cadastro:** criar um novo coletivo durante o cadastro valida a unicidade do nome do coletivo (`domain.NameKey`), o que pode revelar em duas etapas se determinado nome de coletivo já existe (mesmo quando pendente, recusado, congelado ou de outro tipo).
2. **ACL-43 — Força bruta em verificações autenticadas de senha:** a troca de senha autenticada (`POST /senha/trocar`) e a verificação ao vivo de histórico de senha (`POST /senha/verificar`) anteriormente não compartilhavam o contador de bloqueio de login ao receber `current_password` incorreta.
3. **ACL-48 — Nome não confiável em e-mails de confirmação de cadastro:** os e-mails de confirmação enviados a endereços ainda não confirmados (`verify_email.tmpl`) anteriormente interpolavam o campo `Name` informado no formulário, permitindo que um atacante enviasse mensagens com texto ou URLs de phishing para endereços de terceiros.

## Regra Acordada

1. **ACL-39 (Risco Aceito — Sem Alteração de Código):** o produto aceita o risco de baixo valor de enumeração em duas etapas de nomes de coletivos no cadastro. O Agenda Clubber Lite é um calendário comunitário fechado, o cadastro já é restringido pelo limite de 5 tentativas por hora por conexão (`Limits.Signup`; IPv4 ou prefixo /64 do IPv6) e contas não confirmadas (junto aos coletivos pendentes criados por elas) são purgadas automaticamente após 7 dias (`PurgeUnconfirmedSignups`). Nenhuma alteração de código é aplicada.
2. **ACL-43 (Bloqueio de Conta Compartilhado) — substituído nesta parte pela decisão do PO de 2026-11-28 (card ACL-146, "Só por IP"):** a decisão original fazia o login (`POST /entrar`), a troca de senha (`POST /senha/trocar`) e a verificação de histórico (`POST /senha/verificar`) compartilharem um bloqueio da conta de 5 tentativas / 15 minutos (`LoginMaxFailures`, `LoginLockFor`, campos `FailedLogins` e `LockedUntil`). Esse bloqueio por conta está revogado: qualquer pessoa podia trancar a conta de outra errando a senha de propósito. Regra vigente: 5 senhas incorretas vindas de uma mesma conexão (`clientKey`: o endereço IPv4 ou o prefixo /64 do IPv6) bloqueiam essa conexão por 15 minutos, contados a partir da primeira falha da janela, qualquer que seja a conta tentada (`Limits.PasswordFailures`), em `POST /entrar`, `POST /senha/trocar` e `POST /perfil/email` (a troca de e-mail exige a senha atual, `BDR-003`). Uma conta nunca é bloqueada por senhas erradas: `FailedLogins` e `LockedUntil` não mudam mais. Login ou troca bem-sucedidos não zeram a contagem. Durante o bloqueio, `POST /entrar` responde igual a uma senha errada (401, mesma mensagem, sem Argon2, mesmo com a senha certa) e `POST /senha/trocar` e `POST /perfil/email` respondem 429 antes do Argon2. `POST /senha/verificar` nunca conta nem bloqueia; para uma conexão bloqueada responde "pending" sem consultar a conta. O único limite que resta nessa rota é o orçamento `Limits.PasswordCheck` (30 requisições por minuto por usuário, chave `check:<usuário>`, 429 acima disso); `POST /senha/trocar` gasta o mesmo orçamento (chave `change:<usuário>`) antes de qualquer hash. **Consequências aceitas pelo PO:** não há limite por conta contra um ataque vindo de muitos endereços, e quem está com uma sessão aberta pode testar palpites da senha atual em `/senha/verificar` dentro desse orçamento, sem ser bloqueado. Em 2026-11-28 o PO aceitou também o efeito do endereço compartilhado: quem divide o mesmo IP (o mesmo wi-fi, ou a rede móvel de uma operadora que põe muitos clientes atrás de um endereço) divide o bloqueio e os limites, e 5 senhas erradas de uma pessoa bloqueiam o login de todas naquele endereço por até 15 minutos. O Aviso de Privacidade e os Termos de Uso explicam isso (`ADR-004`).
3. **ACL-48 (Saudação Sem Nome para Endereços Não Confirmados):** o template `verify_email.tmpl` (usado na confirmação de cadastro e no reenvio de confirmação) utiliza saudação fixa sem nome (`"Olá!"`) e omite o `Name` enviado no formulário da struct `VerifyEmailData`, impedindo que texto ou URLs fornecidos por terceiros apareçam em e-mails enviados a endereços não confirmados. O template `existing_account.tmpl` continua utilizando o nome já armazenado na conta.

## Exceções e Casos de Borda

- **ACL-43 com `current_password` vazia ou longa demais:** `current_password` vazia ou erros de validação de campo em `POST /senha/trocar`, `current_password` vazia em `POST /perfil/email`, assim como entradas vazias ou acima de `auth.MaxLength` em `POST /senha/verificar`, não contam como senha incorreta nem executam Argon2.
- **ACL-48 em contas já verificadas:** apenas os e-mails de verificação para endereços não confirmados (`verify_email.tmpl`) omitem o nome; e-mails enviados a contas já registradas (`existing_account.tmpl`, e-mails de decisão, lembretes de expiração de senha e avisos de troca de e-mail) preservam o nome armazenado da conta.

## Prova Executável (BDD)

- **ACL-39:** sem alteração de código; mitigações vigentes cobertas por:
  - `internal/web/routes_signup_test.go`: `TestSignupRateLimitPerIP`, `TestSignupSuggestionsRateLimit`
  - `internal/accounts/profile_test.go`: `TestPurgeUnconfirmedSignups`
- **ACL-43:**
  - `internal/auth/limiter_test.go`: `TestLimiterBlockedAsksWithoutCharging`
  - `internal/accounts/password_test.go`: `TestChangePasswordWrongCurrentNeverLocksTheAccount`, `TestChangePasswordHistoryRefusalIsNotAWrongCurrentPassword`, `TestChangePasswordFieldErrorsAreNotAWrongCurrentPassword`, `TestCheckPasswordHistoryWrongCurrentLeavesTheRightOneWorking`, `TestCheckPasswordHistorySkipsStoreAndArgon2OnEmptyOrOverlong`
  - `internal/web/routes_login_test.go`: `TestLoginBlocksTheClientAfterFiveWrongPasswords`, `TestLoginSuccessDoesNotResetTheFailures`, `TestLoginBlockIsPerIPv6Prefix`
  - `internal/web/routes_password_test.go`: `TestPasswordChangeBlocksTheClientAfterFiveWrongCurrentPasswords`, `TestPasswordVerifyChargesNothing`, `TestPasswordVerifyWhileBlockedAnswersPending`
- **ACL-48:**
  - `internal/accounts/signup_test.go`: `TestSignupVerifyEmailOmitsSubmittedName`
  - `internal/accounts/confirm_test.go`: `TestResendConfirmationOmitsSubmittedName`
  - `internal/mail/render_test.go`: `TestRenderEscapesUserText`, `TestRenderRejectsBadInput`
- **Cobertura BDD / UAT:** `ACL-43`: `@BDD-01-14`, `UAT-S4-05`, `UAT-S4-06`; `ACL-48`: `@BDD-01-01`, `@BDD-01-04`, `@BDD-01-08`, `UAT-S1-03`, `UAT-S2-04`, `UAT-S10-02`; `ACL-39`: `@BDD-01-05`, `@BDD-01-09`, `UAT-S1-08`, `UAT-S10-04`.
- **Rastreabilidade:** `ACL-39` (risco aceito, sem commit de código), `ACL-43` (commit `3ac0385`; bloqueio por conta substituído por bloqueio por conexão em `ACL-146`), `ACL-48` (commit `6db5ca5`).
