package dynamic

import (
	"context"
	"fmt"
	"strings"
)

// platformSpoofSource overrides the miniapp-facing platform getters
// (wx.getSystemInfoSync, wx.getDeviceInfo, wx.getSystemInfo, and
// wx.getSystemInfoAsync) without touching __wxConfig.platform or the renderer's
// internal wx.getPlatform().
//
// Why this layer is needed alongside native_platform_hook.js:
// 1. WAServiceMainContext.js module 7166 unconditionally overwrites
//    `res.platform = __wxConfig.platform` after the native getSystemInfo JSAPI
//    returns. Changing __wxConfig.platform itself breaks 67 isAndroid branches
//    inside the PC base library (most fatally routing wx.request / loadFontFace to
//    createRequestTaskAsync / createDownloadTaskAsync, which do not exist in
//    WAPCAdapterAppIndex.js).
// 2. Renderer page-frame.html (WAWebview.js) calls its internal wx.getPlatform()
//    to decide whether <cover-view>/<cover-image> stay on PC Web DOM or switch
//    to Android native overlay views (insertTextView / insertImageView with
//    visibility:hidden on DOM). WMPF PC does not render relative cover-image
//    assets or forward clicks on Android native cover views, breaking custom
//    tabBars (e.g. wx9a37122ec59dd75a). Leaving wx.getPlatform() on "windows"
//    keeps all renderer components on working PC DOM while miniapp logic still
//    sees "android" from getSystemInfo*/getDeviceInfo.
const platformSpoofSource = `((initialTarget) => {
  const state = globalThis.__wmpfPlatformSpoof || (globalThis.__wmpfPlatformSpoof = {installed:true, target:'', patched:0});
  state.target = String(initialTarget || '');
  const seenWx = globalThis.__wmpfPlatformSeenWx || (globalThis.__wmpfPlatformSeenWx = new WeakSet());
  const seenWin = globalThis.__wmpfPlatformSeenWin || (globalThis.__wmpfPlatformSeenWin = new WeakSet());
  const getTarget = () => String((globalThis.__wmpfPlatformSpoof && globalThis.__wmpfPlatformSpoof.target) || '');

  const applyPlatform = (res, target) => {
    if (!target || !res || typeof res !== 'object') return res;
    try {
      res.platform = target;
      if (res.platform === target) return res;
    } catch (e) {}
    try {
      const clone = Object.assign({}, res);
      clone.platform = target;
      return clone;
    } catch (e) {
      return res;
    }
  };

  const patchWx = (w, wx, getT) => {
    if (!wx || typeof wx !== 'object' || seenWx.has(wx)) return false;
    seenWx.add(wx);
    const overrides = {};
    for (const syncName of ['getSystemInfoSync', 'getDeviceInfo']) {
      if (typeof wx[syncName] !== 'function') continue;
      const orig = wx[syncName].bind(wx);
      overrides[syncName] = function(...args) {
        return applyPlatform(orig(...args), getT());
      };
    }
    for (const asyncName of ['getSystemInfo', 'getSystemInfoAsync']) {
      if (typeof wx[asyncName] !== 'function') continue;
      const orig = wx[asyncName].bind(wx);
      overrides[asyncName] = function(opts, ...rest) {
        const t = getT();
        if (!t) return orig(opts, ...rest);
        if (opts && typeof opts === 'object') {
          const wrapped = Object.assign({}, opts);
          if (typeof opts.success === 'function') {
            wrapped.success = function(res, ...more) { return opts.success.call(this, applyPlatform(res, getT()), ...more); };
          }
          if (typeof opts.complete === 'function') {
            wrapped.complete = function(res, ...more) { return opts.complete.call(this, applyPlatform(res, getT()), ...more); };
          }
          const ret = orig(wrapped, ...rest);
          if (ret && typeof ret.then === 'function') {
            return ret.then(res => applyPlatform(res, getT()));
          }
          return ret;
        }
        const ret = orig(opts, ...rest);
        if (ret && typeof ret.then === 'function') {
          return ret.then(res => applyPlatform(res, getT()));
        }
        return ret;
      };
    }
    const names = Object.keys(overrides);
    if (!names.length) return false;
    let allPatched = true;
    for (const name of names) {
      const fn = overrides[name];
      let ok = false;
      try {
        wx[name] = fn;
        ok = wx[name] === fn;
      } catch (e) {}
      if (!ok) {
        try {
          Object.defineProperty(wx, name, {value: fn, writable: true, enumerable: true, configurable: true});
          ok = wx[name] === fn;
        } catch (e) {}
      }
      if (!ok) allPatched = false;
    }
    if (!allPatched && typeof Proxy === 'function') {
      try {
        const proxied = new Proxy(wx, {
          get(target, prop, receiver) {
            if (Object.prototype.hasOwnProperty.call(overrides, prop)) return overrides[prop];
            const val = Reflect.get(target, prop, target);
            return typeof val === 'function' ? val.bind(target) : val;
          }
        });
        seenWx.add(proxied);
        let replaced = false;
        try { w.wx = proxied; replaced = w.wx === proxied; } catch (e) {}
        if (!replaced) {
          try {
            Object.defineProperty(w, 'wx', {value: proxied, writable: true, enumerable: true, configurable: true});
          } catch (e) {}
        }
      } catch (e) {}
    }
    state.patched++;
    return true;
  };

  const installOnWindow = (w) => {
    try {
      if (!w) return;
      if (w !== globalThis) {
        try {
          if (w.__wmpfPlatformSpoof) w.__wmpfPlatformSpoof.target = state.target;
          else w.__wmpfPlatformSpoof = {installed:true, target:state.target, patched:0};
        } catch (e) {}
      }
      const getT = () => String((w.__wmpfPlatformSpoof ? w.__wmpfPlatformSpoof.target : state.target) || '');
      if (w.wx) {
        patchWx(w, w.wx, getT);
      } else if (!seenWin.has(w) && !('wx' in w)) {
        seenWin.add(w);
        try {
          let held;
          Object.defineProperty(w, 'wx', {
            configurable: true,
            enumerable: true,
            get() { return held; },
            set(v) {
              held = v;
              if (v) patchWx(w, v, getT);
            }
          });
        } catch (e) {}
      }
    } catch (e) {}
  };

  const visit = (w) => {
    installOnWindow(w);
    try {
      const frames = w && w.document ? w.document.querySelectorAll('iframe') : [];
      for (const f of frames) visit(f.contentWindow);
    } catch (e) {}
  };

  visit(globalThis);

  if (!state.observing && typeof MutationObserver === 'function' && globalThis.document) {
    state.observing = true;
    try {
      const root = globalThis.document.documentElement || globalThis.document.body;
      if (root) {
        new MutationObserver(() => visit(globalThis)).observe(root, {childList: true, subtree: true});
      }
    } catch (e) {}
    const delays = [50, 200, 600, 1500];
    for (const ms of delays) setTimeout(() => visit(globalThis), ms);
  }
  return {installed: true, target: state.target, patched: state.patched};
})(%s);`

// PlatformSpoofInstall installs (or updates the target of) the miniapp-facing
// platform spoofing wrapper. Passing "" disables spoofing while leaving the
// hook dormant so toggling back on mid-session works without a relaunch.
func (m *Manager) PlatformSpoofInstall(ctx context.Context, target string) (any, error) {
	clean := strings.ToLower(strings.TrimSpace(target))
	if clean == "windows" || clean == "0" || clean == "off" {
		clean = ""
	}
	script := fmt.Sprintf(platformSpoofSource, jsString(clean))
	if _, err := m.AddScript(ctx, script); err != nil {
		return nil, err
	}
	value, err := m.Eval(ctx, script)
	if err != nil {
		return nil, err
	}
	return value, nil
}
