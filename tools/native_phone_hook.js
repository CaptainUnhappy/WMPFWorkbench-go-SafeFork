'use strict';
// native_phone_hook.js -- answers the wx.getPhoneNumber native authorization
// dialog, which Chromium draws with Views (no DOM, so invisible to CDP).
// Embedded into the observer's full source by native/worker/build.ps1 as
// NATIVE_PHONE_HOOK_SOURCE and loaded in the WeChatAppEx browser shell.
//
// Two capabilities, both coordinated through files in WMPF_TEMP_DIR:
//   auto   : wmpf-phone-auto.flag != "0" -> replace ShowPhoneNumberDialog
//            (flue+0x28c56d0) and complete the pending OnceCallback<bool> with
//            true before the dialog is constructed. Zero popup, zero click.
//            The switch is applied live: writing "1"/"0" turns it on/off.
//   manual : wmpf-phone-action-<sid>.txt / wmpf-phone-action.txt carrying
//            "<allow|deny>@<epochMs>" -> press the live dialog's allow button
//            [dlg+0x650] or deny button [dlg+0x658] on the Chromium UI thread,
//            then write wmpf-phone-result-<sid>.txt / wmpf-phone-result.txt.
//
// RVAs are for the pinned runtime (flue.dll 5.10.7300.414, client 0x03070006).
//
// The whole body is wrapped in an IIFE: the observer concatenates several agent
// sources into one script (see native/worker/main.cpp), and native_appid_hook.js
// already declares top-level `const installed`, so a bare top-level `const`
// here would be a redeclaration SyntaxError that aborts the whole script.
(function () {
const RVA_SHOW_MODAL = 0x76028d0;
const RVA_PHONE_VTABLE = 0xa9dee80;
const RVA_PHONE_DTOR = 0x2bdf600;
const RVA_BUTTON_PRESSED = 0x2bdefe0;
const RVA_DELEGATE = 0x28c56d0;

const WM_APP_RESPOND = 0x8042;
const WM_APP_DESTROY = 0x8043;
const GWLP_WNDPROC = -4;
const HWND_MESSAGE = ptr('-3');

const ACTION_TTL_MS = 60000;
const IN_FLIGHT_TIMEOUT_MS = 2000;
const POLL_MS = 200;
const ALLOW_BUTTON_OFFSET = 0x650;
const DENY_BUTTON_OFFSET = 0x658;
const HANDLED_OFFSET = 0x660;

function emit(event, data) { send(Object.assign({event: event, pid: Process.id}, data || {})); }
function attempt(fn) { try { return fn(); } catch (_) { return null; } }

// The Go controller writes the flag/action files under os.TempDir(); the
// observer passes that same directory down as launchConfig.tempDir. Reading it
// from launchConfig is deliberate: Process.environment is undefined in these
// spawned/attached processes, so an env-based lookup silently falls back to
// C:\Windows\Temp and makes the switch look permanently "on" (a missing flag
// reads as enabled). The resolved directory and source are reported in
// phone_hook.ready for diagnosis.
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

let sessionID = '';
try {
    if (typeof launchConfig === 'object' && launchConfig && launchConfig.sessionId) {
        sessionID = String(launchConfig.sessionId).trim();
    }
} catch (_) {}

function readFileText(path) {
    try {
        const f = new File(path, 'r');
        // Frida 17 removed File.readAll(); readText() returns the whole file.
        const text = f.readText();
        f.close();
        return String(text).trim();
    } catch (_) {
        return '';
    }
}
function writeFileText(path, text) {
    try {
        const f = new File(path, 'w');
        f.write(text);
        f.close();
        return true;
    } catch (_) {
        return false;
    }
}
function autoEnabled() { return readFileText(tempDir + 'wmpf-phone-auto.flag') !== '0'; }

// The hook writes both the unsuffixed and the session-scoped result file so the
// controller finds the token whether or not the caller passed session_id; the
// session-scoped file is listed first to match the controller's lookup order.
function controlNames(prefix) {
    const names = [prefix + '.txt'];
    if (sessionID) names.unshift(prefix + '-' + sessionID + '.txt');
    return names;
}
function readAction() {
    const names = controlNames('wmpf-phone-action');
    for (let i = 0; i < names.length; i++) {
        const v = readFileText(tempDir + names[i]);
        if (v) return v;
    }
    return '';
}
function writeResult(token) {
    const names = controlNames('wmpf-phone-result');
    for (let i = 0; i < names.length; i++) writeFileText(tempDir + names[i], token + '\n');
}

const installed = new Set();
let moduleBase = null;
let buttonPressed = null;
let postMessageW = null;
let createWindowExW = null;
let setWindowLongPtrW = null;
let defWindowProcW = null;
let destroyWindow = null;

let phoneVtable = null;
let delegateAddr = null;
let delegateReplacement = null;
let delegateReplaced = false;
let autoOn = false;

const activeDialogs = new Map();
let msgHwnd = ptr(0);
let uiTid = 0;
let staticClass = null;
let emptyTitle = null;
let lastActionToken = '';
let lastActionSeen = '';
let inFlightAction = null;

const wndProc = new NativeCallback(function (hwnd, msg, wparam, lparam) {
    if (msg === WM_APP_DESTROY) {
        setWindowLongPtrW(hwnd, GWLP_WNDPROC, defWindowProcW);
        destroyWindow(hwnd);
        msgHwnd = ptr(0);
        return ptr(0);
    }
    if (msg === WM_APP_RESPOND) {
        const key = lparam.toString();
        const allow = wparam.toInt32() !== 0;
        const pending = inFlightAction;
        inFlightAction = null;
        const entry = activeDialogs.get(key);
        if (!entry) {
            emit('phone_manual.respond_miss', {key: key});
            return ptr(0);
        }
        const dlg = entry.dlg;
        const btn = attempt(() => dlg.add(allow ? ALLOW_BUTTON_OFFSET : DENY_BUTTON_OFFSET).readPointer());
        const handled = attempt(() => dlg.add(HANDLED_OFFSET).readU8());
        if (btn && !btn.isNull() && handled === 0) {
            // Drop the entry before pressing: once clicked, this dialog cannot
            // answer a later ticket, and RVA_PHONE_DTOR may lag behind or the
            // allocator may reuse the same address for the next dialog.
            activeDialogs.delete(key);
            buttonPressed(dlg, btn);
            emit('phone_manual.pressed', {kind: allow ? 'allow' : 'deny', key: key, tid: Process.getCurrentThreadId()});
            if (pending && pending.token) {
                lastActionToken = pending.token;
                writeResult(pending.token);
            }
        } else {
            // An already-handled dialog (e.g. dismissed by the user before its
            // destructor ran) must not consume the ticket; drop it and leave
            // lastActionToken untouched so the next dialog handles the action.
            if (handled !== 0) activeDialogs.delete(key);
            emit('phone_manual.press_skipped', {key: key, handled: handled});
        }
        return ptr(0);
    }
    return defWindowProcW(hwnd, msg, wparam, lparam);
}, 'pointer', ['pointer', 'uint32', 'pointer', 'pointer']);

function ensureRelay() {
    if (!msgHwnd.isNull()) return;
    uiTid = Process.getCurrentThreadId();
    msgHwnd = createWindowExW(0, staticClass, emptyTitle, 0, 0, 0, 0, 0, HWND_MESSAGE, ptr(0), ptr(0), ptr(0));
    if (!msgHwnd.isNull()) setWindowLongPtrW(msgHwnd, GWLP_WNDPROC, wndProc);
    emit('phone_manual.relay_ready', {hwnd: msgHwnd.toString(), tid: uiTid});
}

function onShowModal() {
    return {
        onEnter: function (args) {
            this.isPhone = false;
            attempt(() => {
                const dlg = args[0];
                if (!dlg.isNull() && dlg.readPointer().equals(phoneVtable)) {
                    this.isPhone = true;
                    this.dlg = dlg;
                    ensureRelay();
                }
            });
        },
        onLeave: function (retval) {
            if (!this.isPhone) return;
            const key = this.dlg.toString();
            activeDialogs.set(key, {dlg: this.dlg, tid: Process.getCurrentThreadId()});
            emit('phone_manual.dialog_shown', {key: key, tid: Process.getCurrentThreadId()});
        }
    };
}

function applyAuto(on) {
    if (!delegateAddr) { autoOn = on; return; }
    try {
        if (on && !delegateReplaced) {
            Interceptor.replace(delegateAddr, delegateReplacement);
            delegateReplaced = true;
            emit('phone_auto.on', {});
        } else if (!on && delegateReplaced) {
            Interceptor.revert(delegateAddr);
            delegateReplaced = false;
            emit('phone_auto.off', {});
        }
    } catch (e) {
        emit('phone_auto.error', {phase: on ? 'replace' : 'revert', error: String(e)});
    }
    autoOn = on;
}

function installHooks(m) {
    moduleBase = m.base;
    buttonPressed = new NativeFunction(m.base.add(RVA_BUTTON_PRESSED), 'void', ['pointer', 'pointer']);
    phoneVtable = m.base.add(RVA_PHONE_VTABLE);

    const user32 = Process.getModuleByName('user32.dll');
    createWindowExW = new NativeFunction(user32.getExportByName('CreateWindowExW'), 'pointer',
        ['uint32', 'pointer', 'pointer', 'uint32', 'int', 'int', 'int', 'int', 'pointer', 'pointer', 'pointer', 'pointer']);
    setWindowLongPtrW = new NativeFunction(user32.getExportByName('SetWindowLongPtrW'), 'pointer', ['pointer', 'int', 'pointer']);
    defWindowProcW = new NativeFunction(user32.getExportByName('DefWindowProcW'), 'pointer', ['pointer', 'uint32', 'pointer', 'pointer']);
    postMessageW = new NativeFunction(user32.getExportByName('PostMessageW'), 'int', ['pointer', 'uint32', 'pointer', 'pointer']);
    destroyWindow = new NativeFunction(user32.getExportByName('DestroyWindow'), 'int', ['pointer']);
    staticClass = Memory.allocUtf16String('STATIC');
    emptyTitle = Memory.allocUtf16String('WMPFPhoneDialogRelay');

    // Manual path: register the live dialog so a queued action can press it.
    Interceptor.attach(m.base.add(RVA_SHOW_MODAL), onShowModal());
    Interceptor.attach(m.base.add(RVA_PHONE_DTOR), {
        onEnter: function (args) {
            const key = args[0].toString();
            if (activeDialogs.delete(key)) emit('phone_manual.dialog_destroyed', {key: key});
        }
    });

    // Auto path: never construct the dialog while the switch is on.
    delegateAddr = m.base.add(RVA_DELEGATE);
    delegateReplacement = new NativeCallback(function (rcx, rdx, r8) {
        attempt(() => {
            const slot = r8;
            const cb = slot.readPointer();
            slot.writePointer(ptr(0));
            emit('phone_auto.intercept', {cb: cb.toString(), tid: Process.getCurrentThreadId()});
            if (!cb.isNull()) {
                const invoker = cb.add(8).readPointer();
                // bool must be marshalled as an integer: NativeFunction rejects
                // a JS boolean for this OnceCallback invoker.
                new NativeFunction(invoker, 'void', ['pointer', 'int'])(cb, 1);
                emit('phone_auto.allowed', {});
            }
        });
    }, 'void', ['pointer', 'pointer', 'pointer']);
    applyAuto(autoEnabled());
}

function dispatchManual(token, kind) {
    if (inFlightAction && Date.now() - inFlightAction.since < IN_FLIGHT_TIMEOUT_MS) return false;
    const keys = Array.from(activeDialogs.keys());
    if (!keys.length || msgHwnd.isNull()) return false;
    const key = keys[keys.length - 1];
    inFlightAction = {token: token, kind: kind, key: key, since: Date.now()};
    const posted = postMessageW(msgHwnd, WM_APP_RESPOND, ptr(kind === 'allow' ? 1 : 0), ptr(key));
    emit('phone_manual.dispatched', {kind: kind, key: key, posted: posted !== 0});
    if (posted === 0) {
        inFlightAction = null;
        return false;
    }
    return true;
}

function poll() {
    if (!moduleBase) return;
    if (autoEnabled() !== autoOn) applyAuto(!autoOn);
    let line = readAction();
    if (!line) return;
    const nl = line.indexOf('\n');
    if (nl >= 0) line = line.substring(0, nl).trim();
    if (!line || line === lastActionToken) return;
    if (line !== lastActionSeen) {
        lastActionSeen = line;
        emit('phone_manual.action_seen', {raw: line});
    }
    if (inFlightAction && inFlightAction.token === line && Date.now() - inFlightAction.since < IN_FLIGHT_TIMEOUT_MS) return;
    const parts = line.split('@');
    if (parts.length !== 2) return;
    const kind = parts[0];
    if (kind !== 'allow' && kind !== 'deny') return;
    const ts = parseInt(parts[1], 10);
    if (!ts || Date.now() - ts > ACTION_TTL_MS) return;
    dispatchManual(line, kind);
}

function install(m) {
    if (!m || m.name.toLowerCase() !== 'flue.dll') return;
    const key = m.base.toString();
    if (installed.has(key)) return;
    installed.add(key);
    try {
        installHooks(m);
        emit('phone_hook.installed', {base: key, auto: autoOn, session: sessionID,
            temp_dir: tempDir, temp_source: tempDirSource,
            flag_raw: readFileText(tempDir + 'wmpf-phone-auto.flag')});
    } catch (e) {
        emit('phone_hook.error', {base: key, error: String(e)});
    }
}

Process.attachModuleObserver({onAdded: install});
attempt(() => Process.enumerateModules().forEach(install));
setInterval(poll, POLL_MS);
emit('phone_hook.ready', {
    temp_dir: tempDir,
    temp_source: tempDirSource,
    flag_raw: readFileText(tempDir + 'wmpf-phone-auto.flag'),
    auto: autoEnabled(),
    session: sessionID
});
})();
