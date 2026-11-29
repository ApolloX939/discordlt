-- discordlt: Discord bridge for Luanti, talking to the relay in relay/.
-- Based on discordmt by archfan7411 (MIT).

local http = core.request_http_api()
if not http then
    error("[discordlt] No HTTP API: add discordlt to secure.http_mods")
end

if rawget(_G, "discord") then
    error("[discordlt] A `discord` global already exists. Disable discordmt.")
end

-- discordlt.* settings, falling back to the discord.* names discordmt used
local function setting(name, default)
    local settings = core.settings
    return settings:get("discordlt." .. name)
        or settings:get("discord." .. name)
        or default
end

local url = setting("host", "localhost") .. ":" .. setting("port", "8080")
local TIMEOUT = 10
local POLL_INTERVAL = 0.2

discordlt = {
    text_colorization = setting("text_color", "#ffffff"),
    registered_on_messages = {},
    -- Sends to players only, without relaying to Discord
    chat_send_all = core.chat_send_all,
}
-- Compatibility alias for mods written against discordmt
discord = discordlt

local irc_enabled = core.get_modpath("irc") ~= nil

-- Accounts logged in from Discord, as last reported by the relay
local discord_accounts = {}

-- A fingerprint of the password each account logged in with. Kept in mod
-- storage because the relay's sessions outlive a server restart.
local storage = core.get_mod_storage()
local SESSION_CHECK_INTERVAL = 5

--- Functions returning true (or a reason) if `name` may not use Discord.
discordlt.registered_ban_checks = {}

--- Calls func(author, content, account) for each message from Discord.
--- account is the game account the author logged in as, or nil.
function discordlt.register_on_message(func)
    table.insert(discordlt.registered_on_messages, func)
end

--- Adds a ban check for mods with their own ban lists.
function discordlt.register_ban_check(func)
    table.insert(discordlt.registered_ban_checks, func)
end

discordlt.register_ban_check(function(name)
    return core.get_ban_description(name) ~= ""
end)

-- xban2 only enforces its bans when a player joins, so ask it directly
discordlt.register_ban_check(function(name)
    local xban = rawget(_G, "xban")
    local record = xban and xban.find_entry(name)
    return record and record.banned
end)

local function is_banned(name)
    for _, check in ipairs(discordlt.registered_ban_checks) do
        if check(name) then
            return true
        end
    end
    return false
end

--- Other mods may override this to change how Discord chat looks.
function discordlt.format_chat_message(name, message)
    return ("<%s@Discord> %s"):format(name, message)
end

-- Replaced by the tests
local function transport(request, callback)
    http.fetch(request, callback)
end

local function post(data, callback)
    transport({
        url = url,
        method = "POST",
        data = core.write_json(data),
        extra_headers = { "Content-Type: application/json" },
        timeout = TIMEOUT,
    }, callback or function() end)
end

-- Translated strings carry escape codes that Discord cannot show
local function plain_text(text)
    return core.strip_colors(core.get_translated_string("en", text))
end

--- Posts message to the relay channel, or to the channel or user `id`.
function discordlt.send(message, id)
    post({
        type = "DISCORD-RELAY-MESSAGE",
        content = plain_text(message),
        context = id,
    })
end

local function password_entry(name)
    local entry = core.get_auth_handler().get_auth(name)
    return entry and entry.password
end

local function fingerprint(name)
    local password = password_entry(name)
    return password and core.sha1(password)
end

-- Ends the Discord sessions of an account that is banned, deleted or has had its
-- password changed. Returns whether the account may still be used.
local function check_session(name)
    local reason
    if is_banned(name) then
        reason = "the account is banned."
    elseif storage:get_string("session:" .. name) ~= fingerprint(name) then
        reason = "the password changed. Use `login` again."
    else
        return true
    end
    discord_accounts[name] = nil
    storage:set_string("session:" .. name, "")
    post({ type = "DISCORD_REVOKE", username = name, reason = reason })
    core.log("action", "[discordlt] Ended Discord sessions for " .. name
        .. ": " .. reason)
    return false
end

local function receive_message(message)
    if message.account and not check_session(message.account) then
        message.account = nil
    end
    for _, func in ipairs(discordlt.registered_on_messages) do
        func(message.author, message.content, message.account)
    end
    local text = discordlt.format_chat_message(message.author, message.content)
    discordlt.chat_send_all(core.colorize(discordlt.text_colorization, text))
    if irc_enabled then
        irc.say(text)
    end
    core.log("action", "[discordlt] Message: " .. text)
end

-- Runs a command and returns what it would have told the player
local function execute_command(name, command, params)
    local lines = {}
    local send_player = core.chat_send_player
    function core.chat_send_player(player, message)
        send_player(player, message)
        if player == name then
            lines[#lines + 1] = message
        end
    end
    local ok, success, result = pcall(command.func, name, params)
    core.chat_send_player = send_player

    if not ok then
        core.log("error", "[discordlt] Command failed: " .. tostring(success))
        lines[#lines + 1] = "The command failed with an error."
    elseif result then
        lines[#lines + 1] = result
    elseif success == false then
        lines[#lines + 1] = "Invalid command usage."
    end
    return lines
end

-- Runs one command sent from Discord as the logged-in player
local function run_command(request)
    local name, params = request.name, request.params or ""
    -- One message per command, so lines cannot arrive out of order
    local function reply(message)
        discordlt.send(message, request.context)
    end

    -- The relay's own !status needs no login
    if request.anonymous then
        if request.command ~= "status" then
            return
        end
    elseif is_banned(name) then
        check_session(name)
        return reply("You cannot run commands because you are banned.")
    elseif not check_session(name) then
        return reply("You are no longer logged in.")
    end

    local command = core.registered_chatcommands[request.command]
    if not command then
        return reply(("Command not found: `%s`"):format(request.command))
    end
    if not core.check_player_privs(name, command.privs or {}) then
        return reply("Insufficient privileges.")
    end
    -- Mods that filter or block commands get a say, as for in-game commands
    for _, callback in ipairs(core.registered_on_chatcommands) do
        if callback(name, request.command, params) == true then
            return
        end
    end

    local lines = execute_command(name, command, params)
    if #lines > 0 then
        -- Translate each line before joining them into one message
        for i, line in ipairs(lines) do
            lines[i] = core.get_translated_string("en", line)
        end
        reply(table.concat(lines, "\n"))
    end
end

local function password_matches(name, password)
    local entry = password_entry(name)
    return entry ~= nil and core.check_password_entry(name, entry, password)
end

local handle_response -- defined below; results can carry queued work too

local function check_login(request)
    local name = request.username
    local success = password_matches(name, request.password)
        and not is_banned(name)
    local reset_sessions = false
    if success then
        local key, current = "session:" .. name, fingerprint(name)
        reset_sessions = storage:get_string(key) ~= current
        storage:set_string(key, current)
    end
    core.log("action", ("[discordlt] %s Discord login for %q (Discord user %s)")
        :format(success and "Successful" or "Failed", name, request.user_id))
    post({
        type = "DISCORD_LOGIN_RESULT",
        user_id = request.user_id,
        username = name,
        success = success,
        reset_sessions = reset_sessions,
    }, handle_response)
end

-- Someone posted `login <name> <password>` in a public channel. If the password
-- is right, replace it with the relay's random one (which the relay DMs to
-- them). A wrong password changes nothing, so a fake "leak" cannot reset
-- someone else's account.
local function handle_leak(request)
    local changed = request.password ~= "" and request.new_password ~= ""
        and password_matches(request.username, request.password)
    if changed then
        core.set_player_password(request.username,
            core.get_password_hash(request.username, request.new_password))
        core.log("action", ("[discordlt] Password of %s was posted in a public "
            .. "Discord channel; set a random one"):format(request.username))
    end
    post({
        type = "DISCORD_LEAK_RESULT",
        leak_id = request.leak_id,
        changed = changed,
    }, handle_response)
end

function handle_response(response)
    if not response.succeeded or response.data == "" then
        return
    end
    local data = core.parse_json(response.data)
    if type(data) ~= "table" then
        return
    end
    discord_accounts = {}
    for _, account in ipairs(data.accounts or {}) do
        discord_accounts[account] = true
    end
    for _, notice in ipairs(data.notices or {}) do
        core.chat_send_player(notice.name, notice.text)
    end
    for _, message in ipairs(data.messages or {}) do
        receive_message(message)
    end
    -- Leaks first: a password reset should not wait behind anything else
    for _, request in ipairs(data.leaks or {}) do
        handle_leak(request)
    end
    for _, request in ipairs(data.commands or {}) do
        run_command(request)
    end
    for _, request in ipairs(data.logins or {}) do
        check_login(request)
    end
end

-- One poll at a time, so a slow or missing relay does not pile up requests
local function poll()
    post({ type = "DISCORD-REQUEST-DATA" }, function(response)
        core.after(POLL_INTERVAL, poll)
        if not response.succeeded then
            discord_accounts = {}
        end
        handle_response(response)
    end)
end

-- Notices bans and password changes even when nothing is sent
local function check_sessions()
    core.after(SESSION_CHECK_INTERVAL, check_sessions)
    local names = {}
    for name in pairs(discord_accounts) do
        names[#names + 1] = name
    end
    for _, name in ipairs(names) do
        check_session(name)
    end
end

-- Also sends /msg to a recipient who is logged in from Discord. Anyone else is
-- left to the original command, including its "not online" reply.
local function relay_private_messages()
    local msg = core.registered_chatcommands.msg
    if not msg then
        return
    end
    local original = msg.func
    core.override_chatcommand("msg", {
        func = function(name, param)
            local to, message = param:match("^(%S+)%s(.+)$")
            if not to or not discord_accounts[to] or not check_session(to) then
                return original(name, param)
            end
            post({
                type = "DISCORD_PRIVATE_MESSAGE",
                from = name,
                to = to,
                content = plain_text(message),
            })
            if core.get_player_by_name(to) then
                return original(name, param)
            end
            core.log("action", "DM from " .. name .. " to " .. to
                .. " (Discord): " .. message)
            return true, "Message sent to " .. to .. " on Discord."
        end,
    })
end

-- /time shows the real time in UTC. With an argument it still sets the time of
-- day, through the built-in command (which checks the settime privilege).
local builtin_time = core.registered_chatcommands.time.func
core.override_chatcommand("time", {
    description = "Show the server time (UTC), or set the time of day",
    func = function(name, param)
        if param ~= "" then
            return builtin_time(name, param)
        end
        return true, "Server time: " .. os.date("!%Y-%m-%d %H:%M:%S") .. " UTC"
    end,
})

-- Relay server-wide messages to Discord as well
function core.chat_send_all(message)
    discordlt.chat_send_all(message)
    discordlt.send(message)
end

if irc_enabled then
    local send_local = irc.sendLocal
    function irc.sendLocal(message)
        send_local(message)
        discordlt.send(message)
    end
end

-- Registered late so that mods which handle or block chat run first
core.register_on_mods_loaded(function()
    relay_private_messages()
    core.register_on_chat_message(function(name, message)
        -- "!" keeps a line in the game only
        if message:sub(1, 1) ~= "!" then
            discordlt.send(core.format_chat_message(name, message))
        end
    end)
end)

core.register_on_shutdown(function()
    discordlt.send("*** Server shutting down...")
end)

core.after(0, function()
    discordlt.send("*** Server started!")
    poll()
    check_sessions()
end)

-- Integration tests, only when the mtt test framework is enabled
if core.get_modpath("mtt") and rawget(_G, "mtt") and mtt.enabled then
    assert(loadfile(core.get_modpath(core.get_current_modname()) .. "/mtt.lua"))({
        handle_response = handle_response,
        check_sessions = check_sessions,
        set_transport = function(replacement)
            local previous = transport
            transport = replacement
            return previous
        end,
    })
end
