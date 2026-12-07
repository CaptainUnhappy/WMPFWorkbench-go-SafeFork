'use strict';
// native_platform_hook.js -- reports a mobile platform to miniapp system-info
// APIs while keeping the WMPF base library (__wxConfig.platform) on "windows".
//
// Embedded into the observer's full source by native/worker/build.ps1 as
// NATIVE_PLATFORM_HOOK_SOURCE and loaded in the WeChatAppEx browser shell.
//
// Why per-site instruction hooks instead of overwriting the shared .rdata
// literal (flue+0xB1F15A6):
//   In flue.dll 5.10.7300.414, nine sites reference the same "windows" literal.
//   Sites A/B (0x25D6FB0 / 0x25D7AF0, AppletIndexContainer::GetWXConfig) feed
//   __wxConfig.platform directly into WAServiceMainContext.js. Rewriting the
//   shared literal turns __wxConfig.platform into "android", which flips 67
//   isAndroid branches inside the base library -- most fatally routing
//   wx.request and wx.downloadFile/loadFontFace to createRequestTaskAsync /
//   createDownloadTaskAsync, neither of which exists in WAPCAdapterAppIndex.js.
//
//   Sites C/D/E feed only the miniapp-facing getSystemInfo / getDeviceInfo /
//   getAppBaseInfo builders (each loads rdx = "windows" via `48 8d 15 disp32`
//   and immediately calls base::Value(const char*) at 0x13317f0):
//     Site C: lea @ 0x264BF96 -> hook @ 0x264BF9D  (getSystemInfo A)
//     Site D: lea @ 0x264DE1D -> hook @ 0x264DE24  (getSystemInfo/getDeviceInfo)
//     Site E: lea @ 0x273348B -> hook @ 0x2733492  (getSystemInfo B)
//
//   Attaching an instruction-level probe (a bare function, NOT {onEnter}) right
//   after each LEA replaces rdx with our UTF-8 buffer when the flag is on,
//   leaving .rdata and __wxConfig.platform untouched.
//
// Switch: <TempDir>\wmpf-mobile-platform.flag, polled every POLL_MS.
//   "android"                 -> system-info APIs report "android"
//   "" / "0" / "off" / "windows" -> restore "windows"
// Any other value is rejected and reported.
//
// RVAs are for the pinned runtime (flue.dll 5.10.7300.414, client 0x03070006).
//
// The body is an IIFE because the observer concatenates several agent sources
// into one script; a bare top-level declaration would collide with the others.
(function () {
const RVA_PLATFORM_LITERAL = 0xB1F15A6;
const LITERAL_LEN = 7;
const ORIGINAL = 'windows';
const FLAG_NAME = 'wmpf-mobile-platform.flag';
const POLL_MS = 200;

// Each site executes `48 8d 15 <disp32>` (lea rdx, [rip + disp32]) pointing at
// RVA_PLATFORM_LITERAL, followed immediately by a straight-line sequence before
// `call 0x1813317f0`. Hooking at hookRva lets an instruction-level probe swap
// context.rdx safely without touching .rdata or __wxConfig.platform.
const SYSTEM_INFO_SITES = [
    {name: 'sysinfo_c', leaRva: 0x264BF96, hookRva: 0x264BF9D, gatedBySiteC: true},
    {name: 'sysinfo_d', leaRva: 0x264DE1D, hookRva: 0x264DE24, gatedBySiteC: false},
    {name: 'sysinfo_e', leaRva: 0x273348B, hookRva: 0x2733492, gatedBySiteC: false}
];
// Site C (0x264BF00) is shared by GetWXConfig() (return 0x25D3BCC) and the
// three JSAPI handlers in common_js_api.cc (GetSystemInfo/Sync/Async). Only
// spoof Site C when called from those three JSAPI handlers so __wxConfig stays
// "windows" for the PC base library.
const RVA_SITE_C_ENTRY = 0x264BF00;
const SITE_C_JSAPI_RETURNS = [0x26A70AB, 0x26A75CB, 0x26A7AEB];
const LEA_RDX_RIP_PREFIX = [0x48, 0x8D, 0x15];

const SUPPORTED = {android: 'android'};

function emit(event, data) { send(Object.assign({event: event, pid: Process.id}, data || {})); }
function attempt(fn) { try { return fn(); } catch (_) { return null; } }

// Same TempDir resolution as native_phone_hook.js: launchConfig wins because
// Process.environment is undefined in spawned/attached processes here.
let tempDir = 'C:\\Windows\\Temp\\';
let tempDirSource = 'fallback';
try {
    if (typeof launchConfig === 'object' && launchConfig && launchConfig.tempDir) {
        tempDir = String(launchConfig.tempDir).trim();
        tempDirSource = 'launchConfig.tempDir';
    } else {
        const fromEnv = (Process.environment.WMPF_TEMP_DIR || '').trim();
        if (fromEnv) { tempDir = fromEnv; tempDirSource = 'WMPF_TEMP_DIR'; }
    }
} catch (e) {
    tempDirSource = 'error:' + String(e);
}
if (tempDir && !/[\\/]$/.test(tempDir)) tempDir += '\\';

function readFileText(path) {
    try {
        const f = new File(path, 'r');
        const text = f.readText();
        f.close();
        return String(text).trim();
    } catch (_) {
        return '';
    }
}

// resolveTarget maps the flag to an applied value. '' means "leave the runtime
// alone". Unknown values return {error} so a typo can never half-apply.
function resolveTarget(raw) {
    const v = String(raw || '').trim().toLowerCase();
    if (!v || v === '0' || v === 'off' || v === 'windows') return {value: ''};
    if (SUPPORTED[v]) return {value: SUPPORTED[v]};
    return {error: 'unsupported:' + v};
}

// readLiteral reads exactly LITERAL_LEN bytes via readU8 so the precheck works
// even if a test fixture packs non-NUL bytes right after the literal.
function readLiteral(base) {
    return attempt(() => {
        const adr = base.add(RVA_PLATFORM_LITERAL);
        let out = '';
        for (let i = 0; i < LITERAL_LEN; i++) out += String.fromCharCode(adr.add(i).readU8());
        return out;
    }) || '';
}

function hasLeaRdxPrefix(base, leaRva) {
    return attempt(() => {
        const adr = base.add(leaRva);
        for (let i = 0; i < LEA_RDX_RIP_PREFIX.length; i++) {
            if (adr.add(i).readU8() !== LEA_RDX_RIP_PREFIX[i]) return false;
        }
        return true;
    }) === true;
}

let moduleBase = null;
let literalAddr = null;
let hooksInstalled = false;
let appliedValue = ORIGINAL;
let activePtr = null;
let lastFlagRaw = null;
let lastError = '';
const allocatedStrings = {};
const siteCAllowedThreads = new Map();

function getTargetPtr(value) {
    if (!value) return null;
    if (!allocatedStrings[value]) {
        allocatedStrings[value] = Memory.allocUtf8String(value);
    }
    return allocatedStrings[value];
}

function installSiteHooks(base) {
    const found = readLiteral(base);
    if (found !== ORIGINAL) {
        return {ok: false, step: 'precheck', found: found};
    }
    for (let i = 0; i < SYSTEM_INFO_SITES.length; i++) {
        const site = SYSTEM_INFO_SITES[i];
        if (!hasLeaRdxPrefix(base, site.leaRva)) {
            return {ok: false, step: 'precheck_site', found: site.name};
        }
    }
    literalAddr = base.add(RVA_PLATFORM_LITERAL);
    const allowedReturns = SITE_C_JSAPI_RETURNS.map((rva) => base.add(rva));
    try {
        Interceptor.attach(base.add(RVA_SITE_C_ENTRY), {
            onEnter: function () {
                const tid = Process.getCurrentThreadId();
                this._prevAllowed = siteCAllowedThreads.get(tid);
                const ret = this.returnAddress;
                let ok = false;
                if (ret) {
                    for (let i = 0; i < allowedReturns.length; i++) {
                        if (ret.equals(allowedReturns[i])) { ok = true; break; }
                    }
                }
                siteCAllowedThreads.set(tid, ok);
            },
            onLeave: function () {
                const tid = Process.getCurrentThreadId();
                if (this._prevAllowed === undefined) siteCAllowedThreads.delete(tid);
                else siteCAllowedThreads.set(tid, this._prevAllowed);
            }
        });
    } catch (e) {
        return {ok: false, step: 'attach', found: 'sysinfo_c_entry', wanted: String(e)};
    }
    for (let i = 0; i < SYSTEM_INFO_SITES.length; i++) {
        const site = SYSTEM_INFO_SITES[i];
        const target = base.add(site.hookRva);
        const gated = site.gatedBySiteC;
        try {
            // Bare function argument => Frida instruction-level probe; safe
            // mid-function without modifying the return address on the stack.
            Interceptor.attach(target, function () {
                if (!activePtr) return;
                if (gated && siteCAllowedThreads.get(Process.getCurrentThreadId()) !== true) return;
                if (this.context && this.context.rdx && this.context.rdx.equals(literalAddr)) {
                    this.context.rdx = activePtr;
                }
            });
        } catch (e) {
            return {ok: false, step: 'attach', found: site.name, wanted: String(e)};
        }
    }
    hooksInstalled = true;
    return {ok: true};
}

function applyFlag(reason) {
    if (!moduleBase) return;
    const raw = readFileText(tempDir + FLAG_NAME);
    if (raw === lastFlagRaw && reason === 'poll') return;
    lastFlagRaw = raw;
    const target = resolveTarget(raw);
    if (target.error) {
        if (target.error !== lastError) {
            lastError = target.error;
            emit('platform_hook.rejected', {flag: raw, reason: target.error});
        }
        return;
    }
    lastError = '';
    if (!hooksInstalled) {
        if (target.value) {
            emit('platform_hook.error', {step: 'precheck', found: readLiteral(moduleBase), wanted: target.value, requested: raw});
        }
        return;
    }
    const desired = target.value || ORIGINAL;
    if (desired === appliedValue) return;
    activePtr = target.value ? getTargetPtr(target.value) : null;
    appliedValue = desired;
    emit('platform_hook.applied', {
        value: appliedValue, requested: raw, changed: true,
        source: reason, base: moduleBase.toString(), mode: 'sysinfo_sites'
    });
}

function install(m) {
    if (!m || m.name.toLowerCase() !== 'flue.dll') return;
    const key = m.base.toString();
    if (moduleBase && moduleBase.toString() === key) return;
    moduleBase = m.base;
    hooksInstalled = false;
    appliedValue = ORIGINAL;
    activePtr = null;
    const before = readLiteral(m.base);
    const res = installSiteHooks(m.base);
    emit('platform_hook.installed', {
        base: key, literal: m.base.add(RVA_PLATFORM_LITERAL).toString(),
        before: before, hooks_ok: res.ok, sites: SYSTEM_INFO_SITES.map((s) => s.name),
        temp_dir: tempDir, temp_source: tempDirSource,
        flag_raw: readFileText(tempDir + FLAG_NAME)
    });
    if (!res.ok) {
        emit('platform_hook.error', {step: res.step, found: res.found, wanted: res.wanted, requested: readFileText(tempDir + FLAG_NAME)});
    }
    lastFlagRaw = null;
    applyFlag('install');
}

Process.attachModuleObserver({onAdded: install});
attempt(() => Process.enumerateModules().forEach(install));
setInterval(() => applyFlag('poll'), POLL_MS);
emit('platform_hook.ready', {
    temp_dir: tempDir, temp_source: tempDirSource,
    flag_raw: readFileText(tempDir + FLAG_NAME),
    mode: 'sysinfo_sites'
});
})();
