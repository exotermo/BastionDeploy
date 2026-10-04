# BastionDeploy → Prelo: primeira fatia

O Bastion recebe uma **intenção** assinada, persiste `deploys` + `deploy_intents`, cria um `action-request` no Prelo e consulta `GET /api/v1/action-requests/{id}` a cada tentativa de execução. Somente `APPROVED` com payload, hash, projeto, alvo e prazo válidos chega ao executor. O agente ignora os jobs Redis antigos; `POST /api/v1/deploy/webhook` responde `410`.

## Preparação

1. Aplicar `api/migrations/001_deploy_intents.sql` após a tabela `deploys` existente. A migration só adiciona dados.
2. Definir `PRELO_BASE_URL`, `PRELO_API_KEY`, `PRELO_PROJECT_ID`, `BASTION_ALLOWED_REPOSITORY`, `BASTION_ENVIRONMENT`, `BASTION_TARGET` e `BASTION_APP` na API. O agente usa os mesmos valores de URL, chave e destino. Os templates estão em `api/.env.example` e `agent/.env.example`.
3. Usar chave do projeto Prelo com `actions:request` e `actions:report`. O servidor PR-3 ainda precisa publicar os endpoints. O stub `api/internal/actionrequest/stub.go` é somente para testes locais.
4. Configurar o roteamento externo do `BASTION_TARGET` para a porta local `127.0.0.1:8080` do executor antes de habilitar o fluxo em ambiente real. Esta fatia não cria VM isolada, rota Cloudflared ou rollback.

## Entrada assinada por GitHub Action

O endpoint `POST /api/v1/deploy/intents` recebe JSON com `repository`, `commitSha`, `environment`, `target`, `app`, `workflowRef` e `branch`. `commitSha` deve ser o SHA de 40 caracteres do commit do evento. `repository` e destino devem coincidir com a política local. A assinatura HMAC-SHA256 do corpo vai no header `X-Hub-Signature-256`, usando `GITHUB_WEBHOOK_SECRET` compartilhado com a Action. Uma entrega repetida retorna o mesmo deploy local.

Exemplo de passo em um workflow do repositório a implantar (substitua URL e destino por configuração real):

```yaml
- name: Solicitar deploy ao Bastion
  env:
    BASTION_URL: ${{ secrets.BASTION_URL }}
    BASTION_SECRET: ${{ secrets.BASTION_WEBHOOK_SECRET }}
    REPOSITORY: ${{ github.repository }}
    COMMIT_SHA: ${{ github.sha }}
    WORKFLOW_REF: ${{ github.ref }}
  run: |
    python3 - <<'PY'
    import hashlib, hmac, json, os, urllib.request
    body = json.dumps({
      "repository": os.environ["REPOSITORY"],
      "commitSha": os.environ["COMMIT_SHA"],
      "environment": "staging", "target": "app.example.invalid", "app": "app",
      "workflowRef": os.environ["WORKFLOW_REF"], "branch": os.environ["WORKFLOW_REF"],
    }, separators=(",", ":")).encode()
    signature = hmac.new(os.environ["BASTION_SECRET"].encode(), body, hashlib.sha256).hexdigest()
    request = urllib.request.Request(
      os.environ["BASTION_URL"].rstrip("/") + "/api/v1/deploy/intents",
      data=body, headers={"Content-Type":"application/json", "X-Hub-Signature-256":"sha256="+signature},
      method="POST")
    with urllib.request.urlopen(request, timeout=15) as response:
      print(response.status)
    PY
```

A API responde `202` ao registrar a intenção e o pedido; isso **não** indica aprovação ou execução. Se Prelo estiver indisponível, o intento local permanece pendente e a Action pode repetir a chamada com o mesmo SHA.
