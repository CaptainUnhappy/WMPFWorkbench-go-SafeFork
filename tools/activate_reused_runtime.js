'use strict';
// Experiment: start the native devtools server AFTER a preload becomes real.
// No version/scene/login/main-frame edits; no process-wide once guard.
function applyTargetUrl(runtime) {
    if (typeof launchConfig !== 'object' || !launchConfig) return '';
    const port = Number(launchConfig.targetPort || 0);
    if (!Number.isInteger(port) || port < 1 || port > 65535) return '';
    if (!runtime || typeof runtime.add !== 'function' ||
        (typeof runtime.isNull === 'function' && runtime.isNull())) return '';
    // Use explicit IPv4 loopback (even for port 9421) so flue.dll always dials
    // the exact 127.0.0.1:<port> listener owned by bridge.Server instead of
    // resolving "localhost" to IPv6 ::1 on Windows. Max length is 20 bytes
    // ("ws://127.0.0.1:65535"), which fits in libc++ 24-byte inline SSO (<=22).
    const url = 'ws://127.0.0.1:' + port;
    if (url.length > 22) {
        emit('debug.set_target_url_skipped', {reason: 'url_too_long', port: port, url: url, runtime: runtime.toString()});
        return '';
    }
    // flue.dll 5.10.7300.414 devtools.Start (0x2bac420) copies the std::string
    // at runtime+0x258 (libc++ 24-byte SSO) and only falls back to
    // "ws://localhost:9421" when empty. Only overwrite inline SSO (mark >= 0).
    const str = runtime.add(0x258);
    const mark = str.add(23).readS8();
    if (mark < 0) {
        emit('debug.set_target_url_skipped', {reason: 'heap_sso', port: port, mark: mark, runtime: runtime.toString()});
        return '';
    }
    str.writeUtf8String(url);
    str.add(23).writeS8(url.length);
    emit('debug.set_target_url', {port: port, url: url, runtime: runtime.toString()});
    return url;
}
Process.attachModuleObserver({onAdded(m) {
    if (m.name.toLowerCase() !== 'flue.dll') return;
    const started = new Set();
    const start = new NativeFunction(m.base.add(0x2bac420), 'void', ['pointer', 'pointer']);
    // A fresh runtime can also be constructed without preload reuse.
    Interceptor.attach(m.base.add(0x2bac420), {
        onEnter(a) {
            this.enabledReal = false;
            try {
                const server = a[0];
                const runtime = server.add(8).readPointer();
                const info = runtimeInfo(runtime);
                if (info.preload === 0 && info.version && /^wx[0-9a-f]{16}$/.test(info.appid)) {
                    const targetUrl = applyTargetUrl(runtime);
                    const oldMode = server.add(41).readU8();
                    server.add(41).writeU8(1);
                    this.enabledReal = true;
                    this.server = server;
                    this.runtime = runtime;
                    emit('debug.enable_real', Object.assign(info, {
                        server: server.toString(),
                        old_mode: oldMode,
                        target_port: (typeof launchConfig === 'object' && launchConfig) ? Number(launchConfig.targetPort || 0) : 0,
                        target_url: targetUrl,
                    }));
                }
            } catch(e) { emit('debug.activate_error', {error:String(e)}); }
        },
        onLeave() {
            if (!this.enabledReal || !this.server) return;
            try {
                emit('debug.enable_real.return', {
                    runtime: this.runtime ? this.runtime.toString() : '',
                    server: this.server.toString(),
                    client: this.server.add(16).readPointer().toString(),
                    agent: this.server.add(32).readPointer().toString(),
                });
            } catch (e) { emit('debug.activate_error', {error: String(e), stage: 'enable_real_leave'}); }
        },
    });
    Interceptor.attach(m.base.add(0x25ac620), {
        onEnter(a) { this.runtime = a[0]; },
        onLeave(ret) {
            try {
                const r = this.runtime;
                const info = runtimeInfo(r);
                if (!(ret.toUInt32() & 255) || info.preload !== 0 || !info.version ||
                    !/^wx[0-9a-f]{16}$/.test(info.appid) || started.has(r.toString())) return;
                const container = r.add(1512).readPointer();
                if (container.isNull() || !container.add(64).readPointer().equals(r))
                    throw new Error('Runtime/container identity mismatch');
                const tab = container.add(88).readPointer();
                if (tab.isNull()) throw new Error('Runtime/tab pointer is null');
                const contents = tab.add(56).readPointer();
                const server = r.add(1480).readPointer();
                if (contents.isNull() || server.isNull() || !server.add(8).readPointer().equals(r))
                    throw new Error('Runtime/server identity mismatch');
                applyTargetUrl(r);
                const oldMode = server.add(41).readU8();
                server.add(41).writeU8(1);
                started.add(r.toString());
                emit('debug.activate_reused', Object.assign(info, {server:server.toString(),
                    container:container.toString(), contents:contents.toString(), old_mode:oldMode}));
                start(server, contents);
                emit('debug.activate_reused.return', {runtime:r.toString(),
                    client:server.add(16).readPointer().toString(), agent:server.add(32).readPointer().toString()});
            } catch (e) { emit('debug.activate_error', {error:String(e)}); }
        }
    });
}});
