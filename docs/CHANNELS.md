# IM Channel Setup Guide

Maia can connect to popular messaging platforms so users can chat with the agent directly from their preferred app. Once a channel is configured, messages sent to the bot are forwarded to the Maia agent, and responses are posted back to the conversation.

## Quick Reference

| Channel | Type | Message Editing | Prerequisites |
|---------|------|-----------------|---------------|
| **Telegram** | Webhook (Bot API) | ✅ Supported | Bot token from @BotFather |
| **Slack** | Webhook (Events API) | ✅ Supported | Bot token + signing secret |
| **Discord** | Webhook (Interactions + Gateway) | ✅ Supported | Bot token + application ID |
| **Feishu** | Webhook (Bot API) | ✅ Supported | App ID + app secret |
| **DingTalk** | Webhook (Robot) | ❌ Not supported | Webhook URL + secret |
| **WeChat Work** | Webhook (WeCom) | ❌ Not supported | Webhook URL or app credentials |
| **WhatsApp** | Persistent (WhatsApp Web) | ❌ Not supported | Phone with WhatsApp |

## Webhook URL

All webhook-based channels (Telegram, Slack, Discord, Feishu, DingTalk, WeChat) need a public URL that the platform can call when a message arrives. Maia listens at:

```
https://your-maia-host/api/channels/{channel}/webhook
```

For example, if your Maia instance is at `https://maia.example.com`:

| Channel | Webhook URL |
|---------|-------------|
| Telegram | `https://maia.example.com/api/channels/telegram/webhook` |
| Slack | `https://maia.example.com/api/channels/slack/webhook` |
| Discord | `https://maia.example.com/api/channels/discord/webhook` |
| Feishu | `https://maia.example.com/api/channels/feishu/webhook` |
| DingTalk | `https://maia.example.com/api/channels/dingtalk/webhook` |
| WeChat | `https://maia.example.com/api/channels/wechat/webhook` |

> **Tip:** For local development, use [ngrok](https://ngrok.com/), [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/), or a similar tunnel to expose your local Maia instance to the internet.

---

## Telegram

Telegram bots use the Bot API with webhooks. Users message your bot directly or add it to groups.

### Step 1: Create a Bot

1. Open Telegram and search for **@BotFather**.
2. Send `/newbot` and follow the prompts to set a name and username.
3. BotFather will give you a **bot token** (e.g. `123456789:ABCdefGHIjklMNO...`).

### Step 2: Configure Maia

Add the following to your `config.yaml`:

```yaml
channels:
  telegram:
    enabled: true
    bot_token: "123456789:ABCdefGHIjklMNO..."   # From @BotFather
    # allowed_users:                              # Optional: restrict to specific user IDs
    #   - "12345678"
    #   - "87654321"
```

### Step 3: Set the Webhook

After starting Maia, register the webhook URL with Telegram by running:

```bash
curl -s "https://api.telegram.org/bot<YOUR_BOT_TOKEN>/setWebhook?url=https://your-maia-host/api/channels/telegram/webhook"
```

You should see `{"ok":true,"description":"Webhook was set"}`.

### Step 4: Test

Send a message to your bot in Telegram. You should see a response from Maia.

### Optional: Restrict Access

Set `allowed_users` to a list of Telegram user IDs. Only messages from these users will be processed; all others are silently ignored. To find your Telegram user ID, message [@userinfobot](https://t.me/userinfobot).

### Tips

- **Message length:** Telegram has a 4,096 character limit per message. Maia automatically splits longer responses into multiple messages.
- **Reply threading:** Maia can send replies that reference the original message for context.
- **Message editing:** When Maia updates a response (e.g., during streaming), it edits the existing message in-place rather than sending a new one.

---

## Slack

Slack bots use the Events API with webhook callbacks. Users interact by mentioning the bot in channels or sending direct messages.

### Step 1: Create a Slack App

1. Go to [https://api.slack.com/apps](https://api.slack.com/apps) and click **Create New App** → **From scratch**.
2. Give your app a name and select the workspace.

### Step 2: Configure Bot Capabilities

1. Go to **OAuth & Permissions** and add these **Bot Token Scopes**:
   - `chat:write` — send messages
   - `chat:write.public` — post in channels the bot hasn't joined
   - `chat:write.customize` — use custom username/avatar (optional)
2. Click **Install to Workspace** and copy the **Bot User OAuth Token** (starts with `xoxb-`).
3. Go to **Basic Information** and copy the **Signing Secret**.

### Step 3: Enable Event Subscriptions

1. Go to **Event Subscriptions** and toggle it **On**.
2. Set the **Request URL** to `https://your-maia-host/api/channels/slack/webhook`.
3. Slack will send a URL verification challenge — Maia handles this automatically.
4. Under **Subscribe to bot events**, add:
   - `message.channels` — listen in channels
   - `message.groups` — listen in private channels
   - `message.im` — listen in direct messages
5. Click **Save Changes**.

### Step 4: Configure Maia

```yaml
channels:
  slack:
    enabled: true
    bot_token: "xoxb-xxxx-xxxx-xxxx"        # Bot User OAuth Token
    signing_secret: "xxxxxxxxxxxxxxxxxxxxxxxx" # Signing Secret
    # allowed_channels:                        # Optional: restrict to specific channel IDs
    #   - "C0123456789"
```

### Step 5: Test

Mention your bot in a channel (e.g. `@maia hello`) or send a direct message.

### Tips

- **Signing secret verification** is enabled by default when `signing_secret` is set. Requests with invalid signatures are rejected.
- **Message editing:** Maia edits its messages in-place using `chat.update` when updating a response.
- **Thread replies:** Maia can reply in threads for better conversation organization.
- **Channel filtering:** Use `allowed_channels` to restrict the bot to specific channels.

---

## Discord

Discord bots use the Interactions API (for slash commands) and Gateway events (for messages). Users interact by mentioning the bot in server channels or sending direct messages.

### Step 1: Create a Discord Application

1. Go to [https://discord.com/developers/applications](https://discord.com/developers/applications) and click **New Application**.
2. Give it a name and create it.
3. Copy the **Application ID** from the General Information page.
4. Go to **Bot** settings and click **Add Bot**.
5. Copy the **Bot Token**.
6. Under **Privileged Gateway Intents**, enable:
   - **Message Content Intent** — required to read message content
   - **Server Members Intent** — optional, for member info

### Step 2: Invite the Bot to Your Server

Generate an invite URL from **OAuth2 → URL Generator**:

1. Select scopes: `bot`, `applications.commands`
2. Select permissions: `Send Messages`, `Read Message History`, `Use Slash Commands`
3. Open the generated URL to invite the bot to your server.

### Step 3: Configure Maia

```yaml
channels:
  discord:
    enabled: true
    bot_token: "MTIzNDU2Nzg5..."             # Bot Token
    application_id: "1234567890123456789"      # Application ID
    # allowed_guilds:                           # Optional: restrict to specific server IDs
    #   - "987654321098765432"
```

### Step 4: Set Up the Webhook

Discord supports two modes for receiving messages:

**Option A — Gateway (WebSocket):** If you run a Discord gateway service that forwards `MESSAGE_CREATE` events to Maia, POST the raw gateway event payload to the webhook URL.

**Option B — HTTP Interactions:** Configure the Interactions Endpoint URL in the Discord Developer Portal:
1. Go to **General Information** → **Interactions Endpoint URL**.
2. Set it to `https://your-maia-host/api/channels/discord/webhook`.
3. Discord will send a ping (type 1) to verify — Maia responds automatically.

### Step 5: Test

Mention your bot in a channel (e.g. `@MaiaBot hello`) or send a direct message.

### Tips

- **Message length:** Discord has a 2,000 character limit per message. Maia truncates longer responses.
- **Message editing:** Maia edits messages in-place when updating responses.
- **Interaction verification:** Discord uses Ed25519 signatures. Set `application_id` to enable verification (full Ed25519 verification is recommended for production).
- **Guild filtering:** Use `allowed_guilds` to restrict the bot to specific servers.

---

## Feishu (飞书)

Feishu bots use the Feishu Open API. Users interact by messaging the bot directly or mentioning it in group chats.

### Step 1: Create a Feishu App

1. Go to [https://open.feishu.cn/app](https://open.feishu.cn/app) (or [https://open.larksuite.com/app](https://open.larksuite.com/app) for Lark).
2. Click **Create Custom App**.
3. Fill in the app name and description.

### Step 2: Enable Bot Capability

1. Go to **Add Capabilities** → enable **Bot**.
2. Under **Event Subscriptions**, set the request URL to:
   ```
   https://your-maia-host/api/channels/feishu/webhook
   ```
3. Feishu will send a URL verification challenge — Maia responds automatically.
4. Add the following events:
   - `im.message.receive_v1` — receive messages
5. Under **Permissions & Scopes**, add:
   - `im:message` — send and read messages
   - `im:message:send_as_bot` — send messages as the bot
6. Click **Publish** or **Create a Version** to make the app available.

### Step 3: Configure Maia

```yaml
channels:
  feishu:
    enabled: true
    app_id: "cli_xxxxxxxx"          # App ID from Feishu console
    app_secret: "xxxxxxxxxxxxxxxx"   # App Secret from Feishu console
    verification: "xxxxxxxxxxxxxxxx" # Verification Token from Event Subscriptions
```

### Step 4: Test

Open Feishu, find your bot, and send a message.

### Tips

- **Tenant access tokens** are obtained automatically using `app_id` and `app_secret`. No manual token management needed.
- **Message editing:** Maia uses the PATCH API to edit messages in-place.
- **Verification token** is optional but recommended — it prevents unauthorized webhook calls.

---

## DingTalk (钉钉)

DingTalk robots send messages via webhook URLs. The integration supports outgoing messages (from Maia to DingTalk) via the robot webhook, and incoming messages (from DingTalk to Maia) via callback events.

> **Note:** DingTalk robots cannot edit messages after they are sent. When Maia updates a response, it sends a new message instead.

### Step 1: Create a DingTalk Robot

1. Open DingTalk and go to the group chat where you want the bot.
2. Click **Group Settings** → **Smart Assistants** → **Add Robot**.
3. Select **Custom** (via Webhook).
4. Set the security settings:
   - **Sign** (recommended): Copy the **Secret**.
   - **Keyword** (optional): Set a keyword that must appear in messages.
5. Copy the **Webhook URL** (e.g. `https://oapi.dingtalk.com/robot/send?access_token=xxx`).

### Step 2: Configure Maia

```yaml
channels:
  dingtalk:
    enabled: true
    webhook_url: "https://oapi.dingtalk.com/robot/send?access_token=xxx"
    secret: "SECxxxxxxxxxxxxxxxx"     # From robot security settings (recommended)
    # keyword: "maia"                  # Optional: keyword filter
```

### Step 3: Set Up Incoming Messages (Optional)

To receive messages from DingTalk (not just send), you need to configure the robot's outgoing callback:

1. In the robot settings, set the **HTTP Callback URL** to:
   ```
   https://your-maia-host/api/channels/dingtalk/webhook
   ```
2. When users message the robot, DingTalk will POST the event to Maia.

### Step 4: Test

Send a message to the robot in the DingTalk group chat.

### Tips

- **Signature verification** is enabled when `secret` is set. Maia computes the HMAC-SHA256 signature and appends it to webhook requests.
- **Keyword filter:** If set in DingTalk, messages must contain the keyword to be delivered. Set the same keyword in `config.yaml` for reference.
- **Message editing:** Not supported. Updated responses appear as new messages.
- **@-mention handling:** Maia automatically strips `@bot` prefixes from incoming messages.

---

## WeChat Work / WeCom (企业微信)

WeChat Work (WeCom) supports two modes:

| Mode | Direction | Setup |
|------|-----------|-------|
| **Group bot webhook** | Send only | Webhook URL from group robot |
| **Self-built app** | Bidirectional | App credentials + callback URL |

### Mode 1: Group Bot (Send Only)

This is the simplest setup — Maia can send messages to a group chat, but cannot receive messages.

#### Step 1: Create a Group Robot

1. Open WeCom and go to the group chat.
2. Click **Group Settings** → **Group Robot** → **Add Robot**.
3. Copy the **Webhook URL** (e.g. `https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx`).

#### Step 2: Configure Maia

```yaml
channels:
  wechat:
    enabled: true
    webhook_url: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx"
```

This is sufficient for one-way notifications.

### Mode 2: Self-Built App (Bidirectional)

For full two-way conversations, create a WeCom self-built app.

#### Step 1: Create a WeCom App

1. Log in to the [WeCom Admin Console](https://work.weixin.qq.com/).
2. Go to **App Management** → **Create App**.
3. Set the app name, logo, and visibility.

#### Step 2: Configure the Callback URL

1. In the app settings, go to **Receive Messages** → **Set API Receive**.
2. Set the **URL** to:
   ```
   https://your-maia-host/api/channels/wechat/webhook
   ```
3. Set the **Token** and **EncodingAESKey** (or use the auto-generated ones).
4. WeCom will send a GET verification request — Maia responds with the `echostr` automatically.
5. Copy the **Token**, **EncodingAESKey**, and **Corp ID** (found in My Company → Company Info).

#### Step 3: Configure Maia

```yaml
channels:
  wechat:
    enabled: true
    webhook_url: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx"  # Optional, for group messages
    corp_id: "ww_xxxxxxxxxxxx"                 # Corp ID
    token: "xxxxxxxxxxxxxxxx"                   # Token from callback settings
    encoding_aes_key: "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"  # 43-char key from callback settings
```

#### Step 4: Test

Open WeCom, find your app, and send a message.

### Tips

- **Encryption:** WeCom callback messages are encrypted with AES-256-CBC. Maia handles decryption automatically when `encoding_aes_key` is set.
- **Signature verification:** All callback requests are verified using SHA1 signatures.
- **Message editing:** Not supported. Updated responses appear as new messages.
- **Corp ID verification:** After decryption, Maia verifies the Corp ID matches your configuration to prevent message injection.

---

## WhatsApp

WhatsApp uses a persistent connection via the WhatsApp Web protocol (not webhooks). Authentication is done by scanning a QR code with your phone.

### Step 1: Configure Maia

```yaml
channels:
  whatsapp:
    enabled: true
    session_dir: ".maia/whatsapp"       # Where session data is stored
    allow_from:                           # Phone numbers allowed to chat (E.164 format)
      - "+15551234567"
      - "+8613800138000"
    dm_policy: "allowlist"                # "allowlist", "open", or "disabled"
    # group_enabled: true                 # Enable group chat support
    # group_allow_from:                   # Group JIDs allowed
    #   - "123456789-1234567890@g.us"
```

### Step 2: Connect

1. Start Maia (`make dev`).
2. Open the Maia web UI and go to **Channels**.
3. Click **Connect** next to WhatsApp.
4. A QR code will appear — scan it with your phone (WhatsApp → Settings → Linked Devices → Link a Device).
5. Once scanned, WhatsApp is connected and will persist across restarts.

### Step 3: Test

Send a WhatsApp message to the phone number associated with the session. If you're using `allowlist` policy, make sure the sender's number is in `allow_from`.

### Tips

- **Session persistence:** The session is saved in `session_dir` and automatically reconnects on restart. You only need to scan the QR code once.
- **DM policies:**
  - `allowlist` — only numbers in `allow_from` can chat (default, recommended)
  - `open` — anyone can chat
  - `disabled` — no DMs processed
- **Group chats:** Enable with `group_enabled: true` and specify allowed groups in `group_allow_from`.
- **Message editing:** Not supported by WhatsApp. Updated responses appear as new messages.
- **Message splitting:** WhatsApp has a 65,536 character limit per message. Long responses are automatically split on newline boundaries.

---

## Environment Variable Substitution

You can keep secrets out of your `config.yaml` by using environment variables. Maia expands `$VAR` or `${VAR}` references automatically:

```yaml
channels:
  telegram:
    enabled: true
    bot_token: "$TELEGRAM_BOT_TOKEN"
  slack:
    enabled: true
    bot_token: "$SLACK_BOT_TOKEN"
    signing_secret: "$SLACK_SIGNING_SECRET"
```

Then set the variables in your `.env` file (loaded automatically) or in your shell environment:

```bash
# .env
TELEGRAM_BOT_TOKEN=123456789:ABCdefGHIjklMNO...
SLACK_BOT_TOKEN=xoxb-xxxx-xxxx-xxxx
SLACK_SIGNING_SECRET=xxxxxxxxxxxxxxxxxxxxxxxx
```

---

## Multiple Channels

You can enable multiple channels simultaneously. Each channel is independent:

```yaml
channels:
  telegram:
    enabled: true
    bot_token: "$TELEGRAM_BOT_TOKEN"
  slack:
    enabled: true
    bot_token: "$SLACK_BOT_TOKEN"
    signing_secret: "$SLACK_SIGNING_SECRET"
  feishu:
    enabled: true
    app_id: "$FEISHU_APP_ID"
    app_secret: "$FEISHU_APP_SECRET"
    verification: "$FEISHU_VERIFICATION"
```

Messages from all channels are processed by the same Maia agent. Each conversation is tracked independently by its channel type and channel ID.

---

## Slash Commands

All channels support built-in slash commands that are handled locally without invoking the agent:

| Command | Description |
|---------|-------------|
| `/help` | Show available commands |
| `/new` | Start a new conversation (clears current thread) |
| `/status` | Show current conversation status |

Just type the command in the chat to use it.

---

## Troubleshooting

### Webhook Verification Fails

- **Slack:** Ensure the **Signing Secret** matches and the request URL is correct. Slack verifies by sending a `url_verification` challenge.
- **Feishu:** Maia automatically responds to the challenge. Check that the **Verification Token** matches.
- **Discord:** Maia responds to the interaction ping (type 1) automatically. Ensure the **Application ID** is correct.
- **WeChat Work:** Maia responds to the GET `echostr` challenge. Make sure the **Token** matches the callback settings.

### Bot Doesn't Respond

1. Check that the channel is `enabled: true` in `config.yaml`.
2. Verify the webhook URL is publicly accessible (use `curl` from an external host).
3. Check Maia logs for errors (`make dev` shows logs in the terminal).
4. For Telegram, verify the webhook is set: `curl https://api.telegram.org/bot<TOKEN>/getWebhookInfo`.
5. For Slack/Discord, ensure the bot has the necessary permissions/scopes.

### Messages Are Ignored

- **Allowed lists:** If `allowed_users` (Telegram), `allowed_channels` (Slack), `allowed_guilds` (Discord), or `allow_from` (WhatsApp) are set, only matching messages are processed.
- **Bot messages** are always skipped to prevent loops.
- **Empty messages** are silently ignored.

### Signature/Verification Errors

- **Slack:** Check that `signing_secret` matches the app's signing secret and that your reverse proxy forwards the `X-Slack-Signature` and `X-Slack-Request-Timestamp` headers.
- **DingTalk:** Ensure `secret` matches the robot's security settings.
- **WeChat Work:** Verify that `token` and `encoding_aes_key` match the callback settings exactly.

### QR Code Not Appearing (WhatsApp)

1. Ensure WhatsApp is `enabled: true`.
2. Click **Connect** in the Maia UI.
3. If the session database is corrupted, delete the `session_dir` directory and restart Maia.

### Rate Limiting

- **Telegram:** 30 messages/second per bot. Maia sends one message per response.
- **Slack:** 1 message/second per channel. Short messages may be rate-limited.
- **Discord:** 5 messages/5 seconds per channel. Maia truncates at 2,000 chars.
- **Feishu:** Rate limits vary by app tier.
- **DingTalk:** 20 messages/minute per robot.
- **WeChat Work:** Varies by app configuration.