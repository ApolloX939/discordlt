# API

The table is `discordlt`. `discord` is the same table, kept so mods written for
discordmt keep working. Add `discordlt` to your mod's `optional_depends`.

It does not expose the command interface or logins, and message callbacks only
receive the game account name (never a password) of a logged-in Discord user.

### `discordlt.send(message, [id])`

Sends `message` to the relay channel, or to the channel or user `id` (a string).
Each call is an HTTP request, so group large volumes. The relay cuts messages at
Discord's 2000 character limit, and messages never ping anyone.

### `discordlt.register_on_message(function(author, content, account))`

Called for every message from the relay channel. `author` is the Discord name or
nickname. `account` is the game account the sender is logged in as through
`!login`, or `nil`. The relay sets it, not the sender, so it can be trusted.
Register on startup.

### `discordlt.chat_send_all(message)`

Sends a message to all players without relaying it to Discord.

### `discordlt.format_chat_message(author, content)`

Returns the in-game line for a Discord message. Override it to change the format.

### `discordlt.register_ban_check(function(name))`

Return a true value if `name` must not use Discord: no login, commands or
relayed `/msg`, and existing sessions end. Luanti's ban list and xban2 are
checked already; use this for other ban mods.
