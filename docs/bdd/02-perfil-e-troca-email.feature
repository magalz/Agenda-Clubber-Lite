# language: pt
@BDR-003
Funcionalidade: Edição de Perfil e Troca de E-mail em Duas Etapas

  @BDD-02-01 @BDR-003 @UAT-S5-01 @coberto @esperado
  Cenário: Atualização de nome, telefone e WhatsApp no perfil sem perder sessão nem gerar auditoria
    Dado que um usuário ativo está autenticado e acessa "GET /perfil"
    Quando envia "POST /perfil" com nome válido, telefone de 11 dígitos e "phone_is_whatsapp=1"
    Então o servidor redireciona para "/perfil?msg=perfil-salvo" exibindo ".status--ok" com "perfil salvo."
    E os novos dados ficam persistidos mantendo a sessão ativa e sem criar entrada em "/admin/historico"

  @BDD-02-02 @BDR-003 @UAT-S5-02 @coberto @borda @seguranca
  Cenário: Rejeição de caractere Unicode Cf, telefone inválido e pedido do próprio e-mail atual
    Dado que um usuário ativo está autenticado em "/perfil"
    Quando envia "POST /perfil" com nome contendo "\u200B" ou telefone com menos de 10 dígitos
    Então o servidor responde 422 preservando os valores digitados e exibindo erros de campo
    Quando envia "POST /perfil/email" informando o próprio e-mail atual da conta e a senha atual correta em "current_password"
    Então o servidor responde 422 com erro de campo "este já é o seu e-mail"

  @BDD-02-03 @BDR-003 @UAT-S5-03 @coberto @seguranca
  Cenário: Troca para e-mail ocupado por outra conta preserva anti-enumeração
    Dado que o e-mail "dono@agenda.test" já pertence a outra conta
    Quando um usuário autenticado envia "POST /perfil/email" solicitando troca para "dono@agenda.test" com a senha atual correta
    Então o servidor redireciona para "/perfil?msg=email-pendente" com a mesma mensagem neutra de um endereço livre
    E nenhum token "change_email" é criado, enfileirando apenas "existing_account" para "dono@agenda.test"

  @BDD-02-04 @BDR-003 @UAT-S5-04 @pendente @esperado @seguranca
  Cenário: Jornada completa de troca de e-mail em duas etapas com sobrevivência de sessão
    Dado que um usuário ativo autenticado solicita troca para um novo endereço disponível em "POST /perfil/email", informando a senha atual correta
    Quando o pedido é processado
    Então o e-mail "change_email" com link de 24 horas é enfileirado para o novo endereço e "email_change_notice" para o endereço atual
    E o endereço atual continua ativo enquanto "GET /confirmar-email?token=<token>" exibe apenas o botão sem consumir o token
    Quando o usuário confirma em "POST /confirmar-email"
    Então o endereço da conta é atualizado sem enviar segundo e-mail, a sessão atual permanece autenticada e o redirecionamento leva a "/perfil?msg=email-confirmado"

  @BDD-02-05 @BDR-003 @UAT-S5-04 @coberto @borda
  Cenário: Confirmação pública de troca de e-mail funciona para visitante sem sessão ativa
    Dado que existe um token "change_email" válido para uma conta ativa
    Quando um visitante sem cookie de sessão confirma o token em "POST /confirmar-email"
    Então o e-mail da conta é atualizado no banco e a resposta redireciona para "/perfil?msg=email-confirmado"

  @BDD-02-06 @BDR-003 @UAT-S5-05 @UAT-S5-06 @pendente @borda @concorrencia
  Cenário: Nova solicitação aposenta token anterior e endereço tomado no intervalo retorna erro dedicado
    Dado que um usuário solicita duas trocas de e-mail seguidas para endereços livres distintos
    Quando tenta confirmar o primeiro token em "POST /confirmar-email"
    Então o servidor redireciona para "/perfil?msg=email-invalido" pois o token anterior foi aposentado
    Quando outra conta assume o segundo endereço antes da confirmação do segundo token
    Então "POST /confirmar-email" faz rollback e redireciona para "/perfil?msg=email-em-uso"

  @BDD-02-07 @BDR-003 @UAT-S5-05 @coberto @borda @seguranca
  Esquema do Cenário: Tabela fixa perfilNotices mapeia códigos conhecidos e ignora desconhecidos
    Dado que um usuário ativo autenticado acessa "/perfil?msg=<codigo>"
    Quando a página é renderizada
    Então o tipo visual exibido é "<tipo>" e o texto corresponde a "<texto>"

    Exemplos:
      | codigo              | tipo          | texto                                                                                  |
      | perfil-salvo        | status--ok    | perfil salvo.                                                                          |
      | email-pendente      | status--ok    | se o e-mail estiver disponível, enviamos um link de confirmação. ele vale por 24 horas. |
      | email-confirmado    | status--ok    | e-mail confirmado. seu endereço foi atualizado.                                        |
      | email-invalido      | status--error | este link expirou ou já foi usado.                                                     |
      | email-em-uso        | status--error | este e-mail já está em uso por outra conta. peça a troca novamente.                    |
      | codigo-desconhecido | nenhum        |                                                                                        |

  @BDD-02-08 @BDR-003 @UAT-S5-06 @coberto @seguranca
  Cenário: Rate limit protege solicitação e confirmação de troca de e-mail preservando token em 429
    Dado que um usuário autenticado excede 5 pedidos por hora em "POST /perfil/email"
    Quando envia a 6ª tentativa na mesma hora
    Então o servidor responde 429 com mensagem de excesso de tentativas
    Quando um IP excede 10 tentativas por minuto em "POST /confirmar-email"
    Então o servidor responde 429 mantendo o token no campo oculto para nova tentativa posterior

  @BDD-02-09 @BDR-003 @UAT-S5-01 @browser @acessibilidade
  Cenário: Máscara interativa de telefone no formulário de edição de perfil
    Dado que um usuário autenticado abre "GET /perfil" no navegador
    Quando digita 10 ou 11 dígitos no campo de telefone ou cola um número com prefixo "+55"
    Então o componente "phoneMask" formata automaticamente o número sem erros de console nem violações de CSP

  @BDD-02-10 @BDR-003 @BDR-001 @UAT-S5-07 @UAT-S4-05 @coberto @seguranca
  Cenário: Troca de e-mail exige a senha atual, recusa senha vazia ou errada sem enfileirar nada e bloqueia a conexão após 5 senhas erradas
    Dado que um usuário ativo está autenticado em "/perfil" e pede a troca para um endereço livre
    Quando envia "POST /perfil/email" com "current_password" vazio
    Então o servidor responde 422 com o erro de campo "campo obrigatório" em "current_password" e nenhum e-mail é enfileirado
    Quando envia "POST /perfil/email" com "current_password" incorreto
    Então o servidor responde 422 com o erro "senha atual incorreta" em "current_password", mantém o e-mail digitado e não devolve a senha ao formulário
    E um endereço livre, um endereço ocupado e o próprio endereço atual recebem a mesma recusa, sem token "change_email" e sem e-mail enfileirado
    Quando a mesma conexão acumula 5 senhas incorretas em 15 minutos e envia a 6ª tentativa em "POST /perfil/email" com a senha certa
    Então o servidor responde 429 com "muitas tentativas de senha incorreta desta conexão. espere até 15 minutos." antes de conferir a senha, e a conta nunca é bloqueada

  @BDD-02-11 @BDR-003 @coberto @borda @seguranca
  Cenário: Link de troca de e-mail pedido antes de uma troca ou redefinição de senha é recusado
    Dado que um usuário ativo pediu a troca de e-mail e recebeu o link "change_email"
    Quando a senha da conta é trocada ou redefinida depois do pedido
    E o link é confirmado em "POST /confirmar-email"
    Então o servidor redireciona para "/perfil?msg=email-invalido" com "este link expirou ou já foi usado."
    E o e-mail da conta continua o mesmo

  @BDD-02-12 @BDR-003 @BDR-004 @coberto @borda @seguranca
  Cenário: Link de troca de e-mail de conta que não está ativa é recusado sem gastar o link
    Dado que existe um token "change_email" válido para uma conta bloqueada, desativada ou ainda sem aprovação do Admin
    Quando o link é confirmado em "POST /confirmar-email"
    Então o servidor redireciona para "/perfil?msg=email-invalido" e o e-mail da conta continua o mesmo
    E a recusa não gasta o link, que segue válido
