"""Execute the production Lua with a deterministic Redis command model, no sockets.

This checks script semantics and adversarial ordering. It is not an integration
claim about a real Redis server or redis-go transport.
"""
import ctypes
import ctypes.util
import re
from pathlib import Path

library = ctypes.util.find_library("lua5.4")
if not library:
    raise SystemExit("Lua 5.4 library unavailable; atomic-script check NOT RUN")
lua = ctypes.CDLL(library)
lua.luaL_newstate.restype = ctypes.c_void_p
lua.luaL_openlibs.argtypes = [ctypes.c_void_p]
lua.luaL_loadstring.argtypes = [ctypes.c_void_p, ctypes.c_char_p]
lua.lua_pcallk.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_longlong, ctypes.c_void_p]
lua.lua_tolstring.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_void_p]
lua.lua_tolstring.restype = ctypes.c_char_p
lua.lua_close.argtypes = [ctypes.c_void_p]
source = Path("auction_redis.go").read_text()
scripts = dict(re.findall(r"var (auction\w+Script)\s*=\s*redis.NewScript\(`(.*?)`\)", source, re.S))
program = r'''
local store, ttl, packets, events = {}, {}, {}, {}
redis = {call=function(cmd,key,...)
 local args={...}
 if cmd=='GET' then return store[key]
 elseif cmd=='SET' then store[key]=args[1];ttl[key]=tonumber(args[3]);return 'OK'
 elseif cmd=='DEL' then store[key]=nil;for _,k in ipairs(args) do store[k]=nil end;return 1
 elseif cmd=='HSET' then store[key]=store[key] or {};store[key][args[1]]=args[2];return 1
 elseif cmd=='HGET' then return store[key] and store[key][args[1]]
 elseif cmd=='PEXPIRE' then ttl[key]=tonumber(args[1]);return 1
 elseif cmd=='PUBLISH' then events[#events+1]={key,args[1]};return 1
 else error('unsupported Redis command '..cmd) end
end}
cjson={decode=function(s)return packets[s] end}
KEYS={'active','hash','topic'}
'''
for name, body in scripts.items():
    program += f"\nlocal function {name}()\n{body}\nend\n"
program += r'''
packets.A={activation_id='A',source_time='2026-09-25T08:50:00+09:00',expected_price='100'}
packets.B={activation_id='B',source_time='2026-09-25T08:50:01+09:00',expected_price='200'}
ARGV={'A','A','2400000'};assert(auctionStartScript()==1)
ARGV={'B','B','2400000'};assert(auctionStartScript()==1)
local count=#events
ARGV={'A','invalidated'};assert(auctionRetireScript()==0)
assert(store.active=='B' and store.hash.expected_price=='200' and #events==count)
ARGV={'A','A','2400000'};assert(auctionWriteScript()==0)
assert(store.active=='B' and store.hash.expected_price=='200' and #events==count)
packets.regression={activation_id='B',source_time='2026-09-25T08:50:00+09:00',expected_price='999'}
ARGV={'B','regression','2400000'};assert(auctionWriteScript()==0)
packets.same={activation_id='B',source_time='2026-09-25T08:50:01+09:00',expected_price='201'}
ttl.hash=1;ttl.active=1 -- almost expired: a value write must renew both
ARGV={'B','same','2400000'};assert(auctionWriteScript()==1)
assert(store.hash.expected_price=='201' and ttl.hash==2400000 and ttl.active==2400000)
packets.newer={activation_id='B',source_time='2026-09-25T08:50:01+09:00',expected_price='202',lifecycle_revision='3'}
ARGV={'B','newer','2400000'};assert(auctionWriteScript()==1)
packets.late={activation_id='B',state='unconfirmed',lifecycle_revision='2'}
ARGV={'B','late','2400000'};assert(auctionWriteScript()==0)
assert(store.hash.expected_price=='202')
ARGV={'B','invalidated'};assert(auctionRetireScript()==1)
assert(store.active==nil and store.hash==nil)
ARGV={'B','B','2400000'};assert(auctionWriteScript()==0)
'''
state = lua.luaL_newstate()
try:
    lua.luaL_openlibs(state)
    status = lua.luaL_loadstring(state, program.encode())
    if status == 0:
        status = lua.lua_pcallk(state, 0, 0, 0, 0, None)
    if status:
        raise AssertionError(lua.lua_tolstring(state, -1, None).decode())
finally:
    lua.lua_close(state)
print("production Lua ordering assertions passed; Redis command model, no sockets")
