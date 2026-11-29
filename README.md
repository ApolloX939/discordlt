# discordlt

A Discord bridge for [Luanti](https://www.luanti.org/): a Lua mod plus a small
relay written in Go.

Based on [discordmt](https://github.com/archfan7411/discordmt) by
**archfan7411** (MIT), with fixes by its contributors. Thank you.

- Chat relayed both ways
- Chat starting with `!` stays where it was typed, on both sides
- Optional mirror channels, such as one on a second Discord server
- `!status`, `!time`, `!help` from Discord
- Optional `!login`, `!logout`, `!whoami`, `!msg` and `!cmd` from Discord
- In-game `/msg` reaches players who are logged in from Discord
- In-game `/time` shows the server time in UTC, and still sets the time of day
- A password posted in a public channel is deleted and, if correct, reset
  (with logins off, it is deleted but not checked)
- Optional forwarding of `debug.txt` entries to a channel
- A [small API](API.md) for other mods

## How it works

The mod polls the relay over HTTP every 0.2s. The relay never connects to the
game; it connects out to Discord. The HTTP endpoint has **no authentication**,
so only the game server may be able to reach it. Never publish the port. The
relay listens on `0.0.0.0` by default, which suits a private Docker network.
When running it directly on a machine others can reach, set
`host = "127.0.0.1"`.

### Private messages

While someone is logged in with `!login`, a `/msg` to their account is sent to
them as a Discord DM (and in game too if they are online). Anyone else gets the
normal `/msg` behavior. `!msg <player> <message>` sends one from Discord, in DMs
only.

### Login security

- Sessions end when the account's password changes or the account is banned
  (checked on use and every 5 seconds), on `!logout`, and when the relay
  restarts.
- Bans from Luanti's ban list and from xban2 are honored. Other ban mods can use
  `discordlt.register_ban_check` (see the [API](API.md)).
- Each Discord user gets 5 password attempts per 10 minutes. The game logs
  every attempt.

### `/time`

`/time` on its own shows the real time in UTC. With an argument, such as
`/time 12:00`, it sets the time of day as usual (needs `settime`).

### Mirror channels

`mirror_channel_ids` adds relay channels, for example on another Discord server
that the same bot has been invited to. Chat is mirrored between all relay
channels and the game. Only `!status`, `!time` and `!help` work in a mirror
channel, and messages from it never carry a game account. DMs are not tied to a
server, so anyone who can DM the bot can still `!login` there.

## Setup

1. Create an application in the
   [Discord Developer Portal](https://discord.com/developers/applications), add a
   bot, and enable its **Message Content Intent**. The bot needs *Manage
   Messages* to delete passwords posted publicly.
1b. Invite the bot to the server: https://discord.com/oauth2/authorize?scope=bot&permissions=0&client_id=<APPLICATION-ID>
2. In `relay/` (or any directory you pass with `-config-dir`), copy
   `relay.example.toml` to `relay.toml` and put the token in `relay.local.toml`:

   ```toml
   [bot]
   token = "..."
   ```
3. Enable the mod and add to `minetest.conf`:

   ```
   secure.http_mods = discordlt
   discordlt.host = localhost
   discordlt.port = 8080
   ```
4. Run the relay: `cd relay && go run .`

### Docker

```yaml
services:
    discord_relay:
        build: ./data/mods/discordlt/relay
        volumes:
            - ./discord_config:/config:ro   # relay.toml, relay.local.toml
            - ./data/debug.txt:/logs/debug.txt:ro   # only for [log]
        user: "1000:1000"
        restart: unless-stopped
```

On a Docker network set `discordlt.host = discord_relay` in `minetest.conf`.

## Coming from discordmt

- Disable `discordmt`; the two cannot run together.
- Change `optional_depends = discordmt` to `discordlt` in mods that use it.
- Replace `discordmt` with `discordlt` in `secure.http_mods` /
  `secure.trusted_mods` (this mod only needs `http_mods`).
- `server_time` is no longer needed: `/time` is built in.
- Old `discord.host`, `discord.port` and `discord.text_color` settings still work.
- Convert `relay.conf` to TOML:

| `relay.conf` | TOML |
|---|---|
| `[BOT]`, `[RELAY]`, `[LOG]` | `[bot]`, `[relay]`, `[log]` |
| `channel_id = 123` | `channel_id = "123"` |
| `command_channel_ids = 1, 2` | `command_channel_ids = ["1", "2"]` |
| `levels = ERROR, WARNING` | `levels = ["ERROR", "WARNING"]` |
| `exclude` (one regex per line) | `exclude = ['regex', 'regex']` |

`exclude` patterns use [Go regular expressions](https://pkg.go.dev/regexp/syntax),
which have no lookahead or backreferences. Use single quotes so backslashes are
kept as written.

## Reference Links

- [discordmt@formums](https://forum.luanti.org/viewtopic.php?t=23166)
- [Creating a discord bod & getting a token](https://github.com/reactiflux/discord-irc/wiki/Creating-a-discord-bot-&-getting-a-token) by reactiflux

## Development

Relay:

```sh
cd relay
go vet ./...
go test -race ./...
```

Mod, inside a real Luanti server using
[mtt](https://github.com/BuckarooBanzay/mtt):

```sh
docker build -f test/Dockerfile -t discordlt-mtt .
docker run --rm discordlt-mtt
```

## License

[MIT](LICENSE.md)
