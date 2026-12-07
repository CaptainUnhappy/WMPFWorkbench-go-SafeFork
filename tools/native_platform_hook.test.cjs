'use strict';
// Logic test for tools/native_platform_hook.js. Stubs Frida's Process/Memory/
// Interceptor/File/send so we can verify per-site instruction hooks, Site C
// caller gating (GetWXConfig stays "windows", GetSystemInfo* reports "android"),
// prechecks, live toggle, and that .rdata is never mutated.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const SOURCE = fs.readFileSync(path.join(__dirname, 'native_platform_hook.js'), 'utf8');
const BASE = 0x7ff000000000;
const LITERAL = BASE + 0xB1F15A6;
const SITE_C_ENTRY = BASE + 0x264BF00;
const RET_WXCONFIG = BASE + 0x25D3BCC;
const RET_GET_SYSINFO = BASE + 0x26A70AB;
const RET_GET_SYSINFO_SYNC = BASE + 0x26A75CB;
const RET_GET_SYSINFO_ASYNC = BASE + 0x26A7AEB;
const SITES = [
  {name: 'sysinfo_c', leaRva: 0x264BF96, hookRva: 0x264BF9D},
  {name: 'sysinfo_d', leaRva: 0x264DE1D, hookRva: 0x264DE24},
  {name: 'sysinfo_e', leaRva: 0x273348B, hookRva: 0x2733492},
];

function fakeWorld(initial, opts = {}) {
  const bytes = new Map();
  const put = (addr, text) => {
    for (let i = 0; i < text.length; i++) bytes.set(addr + i, text.charCodeAt(i));
    bytes.set(addr + text.length, 0xEF); // non-NUL sentinel right after 7 bytes
  };
  put(LITERAL, initial);

  const prefix = opts.leaPrefix || [0x48, 0x8D, 0x15];
  for (const site of SITES) {
    prefix.forEach((b, i) => bytes.set(BASE + site.leaRva + i, b));
  }

  const files = new Map();
  const events = [];
  const attaches = new Map(); // hookAddr -> callback or {onEnter, onLeave}
  const allocs = new Map(); // addr -> string
  let nextAlloc = 0x20000000;
  let intervalFn = null;

  class Ptr {
    constructor(addr) { this.addr = addr; }
    add(n) { return new Ptr(this.addr + n); }
    equals(other) { return !!other && this.addr === other.addr; }
    readU8() { return bytes.get(this.addr) || 0; }
    readByteArray(n) {
      const out = [];
      for (let i = 0; i < n; i++) out.push(bytes.get(this.addr + i) || 0);
      return out;
    }
    toString() { return '0x' + this.addr.toString(16); }
  }

  const context = {
    launchConfig: {tempDir: 'C:\\temp\\'},
    Process: {
      id: 4242,
      environment: {},
      getCurrentThreadId() { return 1001; },
      attachModuleObserver(observer) { context.__observer = observer; },
      enumerateModules() { return []; },
    },
    Interceptor: {
      attach(target, cb) {
        if (target.addr === SITE_C_ENTRY) {
          assert.equal(typeof cb, 'object', 'function-entry hook should be {onEnter, onLeave}');
        } else {
          assert.equal(typeof cb, 'function', 'mid-function hook must be an instruction-level function probe');
        }
        attaches.set(target.addr, cb);
      },
    },
    Memory: {
      allocUtf8String(text) {
        const addr = nextAlloc;
        nextAlloc += 0x100;
        allocs.set(addr, text);
        return new Ptr(addr);
      },
      protect() {
        throw new Error('Memory.protect must not be called: .rdata must stay untouched');
      },
    },
    File: class {
      constructor(filePath) { this.path = filePath; }
      readText() {
        if (!files.has(this.path)) throw new Error('ENOENT');
        return files.get(this.path);
      }
      close() {}
    },
    send(payload) { events.push(payload); },
    setInterval(fn) { intervalFn = fn; return 1; },
  };
  context.globalThis = context;

  vm.createContext(context);
  vm.runInContext(SOURCE, context, {filename: 'native_platform_hook.js'});

  const mod = {name: 'flue.dll', base: new Ptr(BASE)};
  return {
    events,
    attaches,
    literal: () => new Ptr(LITERAL).readByteArray(7).map((b) => String.fromCharCode(b)).join(''),
    installModule() { context.__observer.onAdded(mod); },
    poll() { intervalFn(); },
    setFlag(v) { files.set('C:\\temp\\wmpf-mobile-platform.flag', v); },
    invokeSiteC(returnAddr, rdxAddr = LITERAL) {
      const entry = attaches.get(SITE_C_ENTRY);
      const probe = attaches.get(BASE + SITES[0].hookRva);
      assert.ok(entry && probe, 'site C entry and probe must be attached');
      const frame = {returnAddress: new Ptr(returnAddr)};
      entry.onEnter.call(frame);
      const ctx = {rdx: new Ptr(rdxAddr)};
      probe.call({context: ctx});
      entry.onLeave.call(frame);
      return ctx.rdx.addr === LITERAL ? 'windows' : (allocs.get(ctx.rdx.addr) || ctx.rdx.toString());
    },
    invokeSite(siteIndex, rdxAddr = LITERAL) {
      const cb = attaches.get(BASE + SITES[siteIndex].hookRva);
      assert.ok(cb, `site ${SITES[siteIndex].name} must be attached`);
      const ctx = {rdx: new Ptr(rdxAddr)};
      cb.call({context: ctx});
      return ctx.rdx.addr === LITERAL ? 'windows' : (allocs.get(ctx.rdx.addr) || ctx.rdx.toString());
    },
  };
}

test('installs entry gate + per-site probes and leaves .rdata untouched', () => {
  const w = fakeWorld('windows');
  w.installModule();
  const installed = w.events.find((e) => e.event === 'platform_hook.installed');
  assert.ok(installed);
  assert.equal(installed.before, 'windows');
  assert.equal(installed.hooks_ok, true);
  assert.equal(w.attaches.size, SITES.length + 1);
  assert.equal(w.literal(), 'windows');
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO), 'windows');
  assert.equal(w.invokeSite(1), 'windows');
  assert.equal(w.events.filter((e) => e.event === 'platform_hook.applied').length, 0);
});

test('android flag spoofs GetSystemInfo* callers while keeping GetWXConfig on windows', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  assert.equal(w.literal(), 'windows', 'shared literal stays windows');
  // Site C called by GetWXConfig() MUST stay windows
  assert.equal(w.invokeSiteC(RET_WXCONFIG), 'windows', 'GetWXConfig stays windows');
  // Site C called by the three JSAPI handlers MUST report android
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO), 'android');
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO_SYNC), 'android');
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO_ASYNC), 'android');
  // Site D and Site E report android
  assert.equal(w.invokeSite(1), 'android');
  assert.equal(w.invokeSite(2), 'android');
  // Unrelated rdx pointer must not be touched
  assert.equal(w.invokeSite(1, BASE + 0x1234), '0x' + (BASE + 0x1234).toString(16));
  assert.equal(w.events.filter((e) => e.event === 'platform_hook.error').length, 0);
});

test('flag is idempotent: a second poll with the same value emits nothing new', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  const before = w.events.length;
  w.poll();
  assert.equal(w.events.length, before);
  assert.equal(w.invokeSite(1), 'android');
});

test('"0"/"off" restores windows live without restarting', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO), 'android');
  w.setFlag('0');
  w.poll();
  assert.equal(w.invokeSiteC(RET_GET_SYSINFO), 'windows');
  assert.equal(w.invokeSite(1), 'windows');
  const last = w.events.filter((e) => e.event === 'platform_hook.applied').pop();
  assert.equal(last.value, 'windows');
});

test('unsupported value is rejected without enabling spoofing', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('ios');
  w.poll();
  assert.equal(w.invokeSite(1), 'windows');
  const rejected = w.events.find((e) => e.event === 'platform_hook.rejected');
  assert.ok(rejected);
  assert.equal(rejected.reason, 'unsupported:ios');
});

test('mismatched runtime literal or instruction prefix refuses to attach any hooks', () => {
  const w1 = fakeWorld('windxws');
  w1.installModule();
  assert.equal(w1.attaches.size, 0);
  const err1 = w1.events.find((e) => e.event === 'platform_hook.error');
  assert.ok(err1 && err1.step === 'precheck');

  const w2 = fakeWorld('windows', {leaPrefix: [0x90, 0x90, 0x90]});
  w2.installModule();
  assert.equal(w2.attaches.size, 0);
  const err2 = w2.events.find((e) => e.event === 'platform_hook.error');
  assert.ok(err2 && err2.step === 'precheck_site');
});
