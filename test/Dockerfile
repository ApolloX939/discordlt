# Runs the mod's mtt tests in a real server. Build from the repository root.
FROM ghcr.io/luanti-org/luanti:5.18.0
USER root
ADD https://github.com/BuckarooBanzay/mtt.git#361f0e5646ea3279bdfe94233c8b085e3b2169d6 /tmp/world/worldmods/mtt
COPY init.lua mod.conf mtt.lua settingtypes.txt /tmp/world/worldmods/discordlt/
COPY test/game /usr/local/share/luanti/games/discordlt_test
COPY test/world.mt /tmp/world/world.mt
COPY test/minetest.conf /tmp/test.conf
RUN chown -R minetest:minetest /tmp/world /tmp/test.conf
USER minetest
# Passes only if mtt reports that every test finished
ENTRYPOINT ["sh", "-c", "timeout 120 luantiserver --config /tmp/test.conf --world /tmp/world 2>&1 | tee /tmp/log; grep -q 'tests done' /tmp/log"]
