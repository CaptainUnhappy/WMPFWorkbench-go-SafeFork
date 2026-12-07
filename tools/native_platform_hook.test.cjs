'use strict';
// Logic test for tools/native_platform_hook.js. The script runs inside a browser
// shell where Frida provides Process/Memory/File/send; here those globals are
// stubbed with a sparse fake address space so the flag-to-patch-to-verify path
// can be exercised without touching a real runtime.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const SOURCE = fs.readFileSync(path.join(__dirname, 'native_platform_hook.js'), 'utf8');
const BASE = 0x7ff000000000;
const LITERAL = BASE + 0xB1F15A6;

function fakeWorld(initial) {
  const bytes = new Map(); // absolute address -> byte
  const put = (addr, text) => {
    for (let i = 0; i < text.length; i++) bytes.set(addr + i, text.charCodeAt(i));
    // Real runtime: the literal is packed against following data, not NUL
    // terminated. Keep the same shape so a readCString-based implementation
    // fails here exactly as it did in the live session.
    bytes.set(addr + text.length, 0xEF);
  };
  put(LITERAL, initial);

  const files = new Map();
  const events = [];
  const protects = [];
  let intervalFn = null;

  class Ptr {
    constructor(addr) { this.addr = addr; }
    add(n) { return new Ptr(this.addr + n); }
    readCString(max) {
      let out = '';
      for (let i = 0; i < max; i++) {
        const b = bytes.get(this.addr + i) || 0;
        if (b === 0) break;
        out += String.fromCharCode(b);
      }
      return out;
    }
    readByteArray(n) {
      const out = [];
      for (let i = 0; i < n; i++) out.push(bytes.get(this.addr + i) || 0);
      return out;
    }
    readU8() { return bytes.get(this.addr) || 0; }
    writeByteArray(arr) {
      arr.forEach((b, i) => bytes.set(this.addr + i, b));
    }
    toString() { return '0x' + this.addr.toString(16); }
  }

  const context = {
    launchConfig: {tempDir: 'C:\\temp\\'},
    Process: {
      id: 4242,
      environment: {},
      attachModuleObserver(observer) { context.__observer = observer; },
      enumerateModules() { return []; },
    },
    Interceptor: {},
    Memory: {
      protect(addr, len, prot) { protects.push({addr: addr.addr, len: len, prot: prot}); return true; },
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

  const module = {name: 'flue.dll', base: new Ptr(BASE)};
  return {
    context,
    events,
    protects,
    files,
    literal: () => new Ptr(LITERAL).readByteArray(7).map((b) => String.fromCharCode(b)).join(''),
    installModule() { context.__observer.onAdded(module); },
    poll() { intervalFn(); },
    setFlag(v) { files.set('C:\\temp\\' + 'wmpf-mobile-platform.flag', v); },
    flagPath: 'C:\\temp\\wmpf-mobile-platform.flag',
    names: () => events.map((e) => e.event),
  };
}

test('installs and reports the literal before any flag is set', () => {
  const w = fakeWorld('windows');
  w.installModule();
  const installed = w.events.find((e) => e.event === 'platform_hook.installed');
  assert.ok(installed, 'platform_hook.installed emitted');
  assert.equal(installed.before, 'windows');
  assert.equal(w.literal(), 'windows', 'literal untouched without flag');
  assert.equal(w.events.filter((e) => e.event === 'platform_hook.applied').length, 0);
});

test('android flag rewrites the 7-byte literal in place and is verified', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  assert.equal(w.literal(), 'android');
  const applied = w.events.find((e) => e.event === 'platform_hook.applied');
  assert.ok(applied, 'platform_hook.applied emitted');
  assert.equal(applied.value, 'android');
  assert.equal(applied.changed, true);
  assert.equal(w.events.filter((e) => e.event === 'platform_hook.error').length, 0);
});

test('flag is idempotent: a second poll with the same value emits nothing new', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  const before = w.events.length;
  w.poll();
  assert.equal(w.events.length, before, 'no duplicate event for unchanged flag');
  assert.equal(w.literal(), 'android');
});

test('"0"/"off" restores the original bytes', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('android');
  w.poll();
  assert.equal(w.literal(), 'android');
  w.setFlag('0');
  w.poll();
  assert.equal(w.literal(), 'windows', 'restored');
  const last = w.events.filter((e) => e.event === 'platform_hook.applied').pop();
  assert.equal(last.value, 'windows');
});

test('unsupported value is rejected without touching memory', () => {
  const w = fakeWorld('windows');
  w.installModule();
  w.setFlag('ios'); // 3 bytes; the setPlatform call site hardcodes len=7
  w.poll();
  assert.equal(w.literal(), 'windows');
  const rejected = w.events.find((e) => e.event === 'platform_hook.rejected');
  assert.ok(rejected, 'rejection reported');
  assert.equal(rejected.reason, 'unsupported:ios');
});

test('a literal that is neither "windows" nor the target is never overwritten', () => {
  const w = fakeWorld('windxws'); // different runtime build
  w.installModule();
  w.setFlag('android');
  w.poll();
  assert.equal(w.literal(), 'windxws', 'unknown layout left alone');
  const err = w.events.find((e) => e.event === 'platform_hook.error');
  assert.ok(err, 'mismatch reported');
  assert.equal(err.step, 'precheck');
});
