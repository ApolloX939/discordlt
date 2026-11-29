-- Integration tests, run inside the real engine by the `mtt` mod.
-- Enable with `mtt_enable = true`. Do not enable on a live server.
local internal = ...

-- Runs fn with requests to the relay captured instead of sent. Waits a step so
-- that everything registered after mods load (/msg, chat relaying) is in place.
local function register(name, fn)
    mtt.register(name, function(callback)
        core.after(0, function()
            local sent = {}
            local send_player = core.chat_send_player
            local told = {}
            local transport = internal.set_transport(function(request)
                sent[#sent + 1] = core.parse_json(request.data)
            end)
            function core.chat_send_player(player, message)
                told[#told + 1] = { player = player, message = message }
            end

            fn(sent, told)

            core.chat_send_player = send_player
            internal.set_transport(transport)
            internal.handle_response({ succeeded = true, data = "{}" })
            callback()
        end)
    end)
end

local function reply(data)
    internal.handle_response({ succeeded = true, data = core.write_json(data) })
end

local function create_player(name, password, privs)
    local auth = core.get_auth_handler()
    if not auth.get_auth(name) then
        auth.create_auth(name, core.get_password_hash(name, password))
    end
    core.set_player_password(name, core.get_password_hash(name, password))
    core.set_player_privs(name, privs or { shout = true })
end

local function say(message)
    for _, handler in ipairs(core.registered_on_chat_messages) do
        if handler("alice", message) == true then
            return
        end
    end
end

register("discordlt: discord alias", function()
    assert(discord == discordlt)
end)

register("discordlt: chat starting with ! is not relayed", function(sent)
    say("!secret")
    assert(#sent == 0, "relayed a ! line")
    say("hello")
    assert(#sent == 1 and sent[1].content:find("hello", 1, true))
end)

register("discordlt: /msg without a Discord login is unchanged", function(sent)
    local ok = core.registered_chatcommands.msg.func("alice", "nobody hi")
    assert(ok == false)
    assert(#sent == 0)
end)

register("discordlt: /msg reaches a Discord login", function(sent)
    reply({ accounts = { "bob" } })
    local ok = core.registered_chatcommands.msg.func("alice", "bob hi there")
    assert(ok == true)
    assert(sent[1].type == "DISCORD_PRIVATE_MESSAGE")
    assert(sent[1].from == "alice" and sent[1].to == "bob")
    assert(sent[1].content == "hi there")
end)

register("discordlt: notices reach the sender", function(_, told)
    reply({ notices = { { name = "alice", text = "not delivered" } } })
    assert(told[1].player == "alice" and told[1].message == "not delivered")
end)

register("discordlt: login checks the password", function(sent)
    create_player("mtt_login", "right")
    reply({ logins = {
        { username = "mtt_login", password = "right", user_id = "1" },
        { username = "mtt_login", password = "wrong", user_id = "2" },
    } })
    assert(sent[1].success == true)
    assert(sent[2].success == false)
end)

register("discordlt: a leaked password is only reset if correct", function(sent)
    create_player("mtt_leak", "old")
    local function matches(password)
        local entry = core.get_auth_handler().get_auth("mtt_leak")
        return core.check_password_entry("mtt_leak", entry.password, password)
    end
    reply({ leaks = { { leak_id = "a", username = "mtt_leak",
        password = "guess", new_password = "new" } } })
    assert(sent[1].changed == false and matches("old"))
    reply({ leaks = { { leak_id = "b", username = "mtt_leak",
        password = "old", new_password = "new" } } })
    assert(sent[2].changed == true and matches("new"))
end)

register("discordlt: Discord commands check privileges and filters", function(sent)
    create_player("mtt_cmd", "pw", {})
    local request = { name = "mtt_cmd", command = "msg", params = "nobody hi" }
    reply({ commands = { request } })
    assert(sent[1].content == "Insufficient privileges.")

    core.set_player_privs("mtt_cmd", { shout = true })
    local filters = core.registered_on_chatcommands
    table.insert(filters, 1, function() return true end)
    reply({ commands = { request } })
    table.remove(filters, 1)
    assert(#sent == 1, "a blocked command still ran")
end)

register("discordlt: /time shows UTC and still sets the time", function()
    local time = core.registered_chatcommands.time.func
    create_player("mtt_time", "pw", {})
    local ok, message = time("mtt_time", "")
    assert(ok and message:match("^Server time: .* UTC$"), message)

    assert(time("mtt_time", "12:00") == false, "set without settime")
    core.set_player_privs("mtt_time", { settime = true })
    local before = core.get_timeofday()
    assert(time("mtt_time", "18:00") == true)
    assert(math.abs(core.get_timeofday() - 0.75) < 0.01)
    core.set_timeofday(before)
end)
