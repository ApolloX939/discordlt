# discordlt

A Discord bridge for [Luanti](https://www.luanti.org/): a Lua mod plus a small
relay written in Go.

Based on [discordmt](https://github.com/archfan7411/discordmt) by
**archfan7411** (MIT), with fixes by its contributors. Thank you.

- Chat relayed both ways
- `!status`, `!time`, `!help` from Discord
- Optional `!login` and `!cmd` to run in-game commands from Discord
- A password posted in a public channel is deleted and, if correct, reset
- Optional forwarding of `debug.txt` entries to a channel
- A [small API](API.md) for other mods

## How it works

The mod polls the relay over HTTP every 0.2s. The relay never connects to the
game; it connects out to Discord. The HTTP endpoint has **no authentication**,
so only the game server may be able to reach it. Never publish the port.

## Setup

1. Create an application in the
   [Discord Developer Portal](https://discord.com/developers/applications), add a
   bot, and enable its **Message Content Intent**. The bot needs *Manage
   Messages* to delete passwords posted publicly.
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

On a Docker network set `host = "0.0.0.0"` in `relay.toml` and
`discordlt.host = discord_relay` in `minetest.conf`.

## Coming from discordmt

- Disable `discordmt`; the two cannot run together.
- Change `optional_depends = discordmt` to `discordlt` in mods that use it.
- Replace `discordmt` with `discordlt` in `secure.http_mods` /
  `secure.trusted_mods` (this mod only needs `http_mods`).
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

## Development

```sh
cd relay
go vet ./...
go test -race ./...
```

## License

[MIT](LICENSE.md)
