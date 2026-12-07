'use strict';
// native_platform_hook.js -- reports a mobile platform instead of "windows".
//
// Embedded into the observer's full source by native/worker/build.ps1 as
// NATIVE_PLATFORM_HOOK_SOURCE and loaded in the WeChatAppEx browser shell.
//
// Why a memory rewrite instead of a call hook: the WMPF system-info builders do
// not compute the platform, they copy one shared .rdata literal. In flue.dll
// 5.10.7300.414 that literal is "windows" (7 bytes, no terminator padding), and
// every consumer points at the same address:
//
//   flue+0xB1F15A6  "windows"
//     0x25d7262  platform  (system info)      0x264de1d  platform
//     0x25d8299  platform  (system info)      0x273348b  platform
//     0x264bf96  platform  (system info)      0x273cc10  platform
//     0x8d896c1  setPlatform(value, len=7) -> renderer wx.getPlatform()
//     0x26a86a6  system="windows" (device info)
//     0x9e5aea7  string getter
//
// Rewriting those 7 bytes changes all of them in one step, so the appservice
// (wx.getSystemInfo/getSystemInfoAsync) and the renderer (wx.getPlatform) agree.
// The replacement must also be 7 bytes because 0x8d896c1 passes len=7 to
// setPlatform explicitly; a shorter value there would publish trailing garbage.
//
// Switch: <TempDir>\wmpf-mobile-platform.flag, applied live every POLL_MS.
//   "android"  -> patch "windows" -> "android"   (on, the debug default)
//   "" / "0" / "off" / "windows"                 (off, original bytes restored)
// Any other value is rejected and reported; the hook never guesses a length.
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

const SUPPORTED = {android: 'android'}; // 7-byte values only
const SUPPORTED_VALUES = Object.keys(SUPPORTED).map((k) => SUPPORTED[k]);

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

// readLiteral reads exactly the 7 bytes. A C-string read is wrong here: the
// literal is packed against following data with no NUL terminator, so
// readCString(8) returns "windows\xEF" and would defeat the precheck.
function readLiteral(base) {
    return attempt(() => {
        const raw = base.add(RVA_PLATFORM_LITERAL).readByteArray(LITERAL_LEN);
        let out = '';
        for (let i = 0; i < LITERAL_LEN; i++) out += String.fromCharCode(raw[i]);
        return out;
    }) || '';
}

// writeLiteral flips the shared literal between "windows" and the target and
// verifies the bytes afterwards; a failed verification is reported and rolled
// back rather than assumed to have worked.
function writeLiteral(base, value) {
    const adr = base.add(RVA_PLATFORM_LITERAL);
    const current = readLiteral(base);
    const text = value || ORIGINAL;
    // Only a known literal may be rewritten: anything else means the runtime
    // build does not match this RVA table and must be left alone.
    const known = current === ORIGINAL || SUPPORTED_VALUES.indexOf(current) >= 0;
    if (!known) return {ok: false, step: 'precheck', found: current};
    if (current === text) return {ok: true, unchanged: true, value: text};
    if (text.length !== LITERAL_LEN) return {ok: false, step: 'length', value: text};
    const bytes = [];
    for (let i = 0; i < LITERAL_LEN; i++) bytes.push(text.charCodeAt(i));
    if (!attempt(() => Memory.protect(adr, LITERAL_LEN, 'rw-'))) {
        return {ok: false, step: 'protect'};
    }
    attempt(() => adr.writeByteArray(bytes));
    Memory.protect(adr, LITERAL_LEN, 'r--');
    const after = readLiteral(base);
    if (after !== text) {
        return {ok: false, step: 'verify', found: after, wanted: text};
    }
    return {ok: true, value: after};
}

let moduleBase = null;
let moduleState = {};
let lastFlagRaw = null;
let lastError = '';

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
    const res = writeLiteral(moduleBase, target.value);
    if (res.ok && res.unchanged) return;
    if (res.ok) {
        moduleState.applied = res.value || 'windows';
        emit('platform_hook.applied', {
            value: moduleState.applied, requested: raw, changed: !res.unchanged,
            source: reason, base: moduleBase.toString()
        });
    } else {
        emit('platform_hook.error', {step: res.step, found: res.found, wanted: res.wanted, requested: raw});
    }
}

function install(m) {
    if (!m || m.name.toLowerCase() !== 'flue.dll') return;
    const key = m.base.toString();
    if (moduleBase && moduleBase.toString() === key) return;
    moduleBase = m.base;
    moduleState = {base: key, applied: ''};
    emit('platform_hook.installed', {
        base: key, literal: m.base.add(RVA_PLATFORM_LITERAL).toString(),
        before: readLiteral(m.base), temp_dir: tempDir, temp_source: tempDirSource,
        flag_raw: readFileText(tempDir + FLAG_NAME)
    });
    lastFlagRaw = null;
    applyFlag('install');
}

Process.attachModuleObserver({onAdded: install});
attempt(() => Process.enumerateModules().forEach(install));
setInterval(() => applyFlag('poll'), POLL_MS);
emit('platform_hook.ready', {
    temp_dir: tempDir, temp_source: tempDirSource,
    flag_raw: readFileText(tempDir + FLAG_NAME)
});
})();
