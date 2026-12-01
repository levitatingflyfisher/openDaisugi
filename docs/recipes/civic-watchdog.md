# Recipe: Sovereign Civic Watchdog

| Slot | Filled by |
|---|---|
| Agent harness | `sprig` or Claude Code (local) |
| Model | any agent profile (`claude-code`, `anthropic`, `openai` including `https://api.x.ai/v1`, `agy`, or local Ollama) |
| Long-term vote memory | isolated Pando R2 store (`civic-watchdog`, never `work` or `home`) |
| Outbound safety check | `daisugi warden --enforce` with `examples/civic-watchdog/warden-civic-envelope.yaml` |
| Human approval UI | terminal (`daisugi warden approve`) or `coppice` phone card |

One command to configure the profile, private Pando store, and warden hook:

```bash
daisugi recipe apply civic-watchdog \
  --set workspace=~/civic-watchdog \
  --set wire=openai \
  --set base_url=https://api.x.ai/v1 \
  --set key_env=XAI_API_KEY \
  --set model=grok-3 \
  --yes
```

Or run completely locally on Ollama or Claude Code by changing `--set wire`.

## Enforce "Nothing Goes Out Without Your Eyes"

Register the strict draft-only civic envelope and arm enforce mode:

```bash
daisugi warden register examples/civic-watchdog/warden-civic-envelope.yaml
daisugi install --only warden --enforce
```

Under this envelope:
- **Allowed automatically:** reading municipal portals (`*.legistar.com`, `*.granicus.com`, `*.civicclerk.com`, `*.boarddocs.com`, `*.gov`, `*.us`), querying the isolated `civic-watchdog` Pando store (`pando/view`, `pando/zoom`, `pando/recall`, `pando/date`), extracting budgets, and writing drafts into `drafts/**`.
- **Hard-denied (exit 2) until human approval:** `send_email`, `submit_foia`, `post_comment`, and `file_records_request`. Every outbound attempt emits a one-call proposal (`daisugi warden approve cmd-...`) that you inspect and approve once from your terminal or Coppice phone card.

## Inspect & Revert

```bash
daisugi recipe show civic-watchdog
daisugi recipe revert civic-watchdog --yes
```
