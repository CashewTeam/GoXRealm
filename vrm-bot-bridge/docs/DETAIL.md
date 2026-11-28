VRM Bridge receives text messages from other players in a VRMLanServer room over WebSocket and delivers them as new turns in a DSH session. The built-in `vrm-bot` MCP connection lets agents reply, check room state, take screenshots, move, sit, change avatars, play animations, and speak.

![The DSH agent exchanges commands and state with the VRM bot](preview.svg)

## Bind a session

1. Make sure the VRMLanServer bot service is running and the bot has joined a room. The default service address is `http://127.0.0.1:25600`.
2. Open **Settings → VRM Bridge**, select the session that should receive room chat, and click **Save**. The same controls are available on the plugin's detail page.
3. Keep the target session open. If it goes offline, chat is routed to the newest active root session. To clear the binding, select **Follow the newest session** and save.

Binding changes take effect immediately.

## MCP connection

Under **Settings → VRM Bridge → MCP connection**, enter the full endpoint (default `http://127.0.0.1:25600/mcp`) and the bot token, then click **Save** at the bottom. The same button also saves the session binding. DSH reconnects MCP when its configuration changes. The token is kept in DSH's credential store, and the settings page shows only whether it is configured.
