package lualint

// Environment holds the globals a driver can read without defining them: Lua
// 5.1's standard library, LuaJIT's additions (drivers run with jit="1"), and
// the tables Director provides.
var Environment = map[string]bool{
	// Lua 5.1 base library and standard tables.
	"_G": true, "_VERSION": true, "assert": true, "collectgarbage": true, "dofile": true,
	"error": true, "gcinfo": true, "getfenv": true, "getmetatable": true, "ipairs": true,
	"load": true, "loadfile": true, "loadstring": true, "module": true, "newproxy": true,
	"next": true, "pairs": true, "pcall": true, "print": true, "rawequal": true,
	"rawget": true, "rawset": true, "require": true, "select": true, "setfenv": true,
	"setmetatable": true, "tonumber": true, "tostring": true, "type": true, "unpack": true,
	"xpcall": true, "coroutine": true, "debug": true, "io": true, "math": true, "os": true,
	"package": true, "string": true, "table": true,
	// LuaJIT.
	"bit": true, "jit": true,
	// DriverWorks: the C4 API, the driver's tables, and the two interfaces
	// with their own namespace (the Scheduler Agent and system event IDs).
	"C4": true, "Properties": true, "Variables": true, "PersistData": true,
	"C4Scheduler": true, "C4SystemEvents": true,
}
