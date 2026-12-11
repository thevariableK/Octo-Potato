package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const mockWailsRuntimeJS = `
const params = new URLSearchParams(window.location.search);
const theme = params.get('theme') || 'ditherfield';
const scenario = params.get('scenario') || 'host-idle';

const apps = [
  { id: 'fika', name: 'SPT/Tushonka + Fika', ports: 'TCP 6969, UDP 25565', status: 'candidate' },
  { id: 'jellyfin', name: 'Jellyfin', ports: 'TCP 8096', status: 'candidate' },
  { id: 'factorio', name: 'Factorio', ports: 'UDP 34197', status: 'candidate' },
];

const scenarios = {
  'host-idle': {
    seq: 1,
    theme,
    protocolSupported: true,
    protocolRegistered: false,
    protocolHolder: 'potato.exe (console)',
    hostShare: 'fika',
    defaultUnset: false,
    host: { phase: 'idle', message: 'waiting' },
    join: { phase: 'idle', message: 'waiting' },
    shares: [
      { name: '', label: 'Default identity', service: 'nothing chosen yet', status: 'stopped', canMove: false },
      { name: 'fika', label: 'fika', service: 'SPT/Tushonka + Fika · TCP 6969, UDP 25565', status: 'stopped', friends: '3 friends', tcp: '6969', udp: '25565', target: '127.0.0.1' },
      { name: 'jellyfin', label: 'jellyfin', service: 'Jellyfin · TCP 8096', status: 'stopped', friends: '1 friend', tcp: '8096', udp: '—', target: '127.0.0.1' },
    ],
    apps,
    pendingFriends: [],
    friends: [],
  },
  'host-rich': {
    seq: 2,
    theme,
    protocolSupported: true,
    protocolRegistered: true,
    settingsWarning: 'Settings file was reset after an unexpected write; using default theme.',
    hostShare: 'fika',
    host: {
      phase: 'ready',
      run: 3,
      message: 'hosting fika (TCP 6969 accepting)',
      invite: 'potato://join/tcAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8?v=1&app=fika&tcp=6969&udp=25565',
    },
    join: { phase: 'idle', message: 'waiting' },
    hostRefusal: {
      code: 'audience-change',
      title: 'Existing friends would reach a new service',
      message: 'Starting with these ports lets previously approved friends reach TCP 8096.',
      advice: 'Confirm to keep existing approvals, or create a separate share.',
      separateApp: 'jellyfin',
      audience: {
        share: 'fika',
        recorded: 'TCP 6969, UDP 25565 on 127.0.0.1',
        requested: 'TCP 6969, 8096, UDP 25565 on 127.0.0.1',
        who: 'These approved friends would keep access:',
        friends: ['0a1b2c3d4e (Alice)', '5f6e7d8c9b (Bob)'],
        blocked: 1,
      },
    },
    shares: [
      { name: '', label: 'Default identity', service: 'TCP 7777 on 127.0.0.1', status: 'stopped', friends: '2 friends', canMove: true, tcp: '7777', udp: '—', target: '127.0.0.1' },
      { name: 'fika', label: 'fika', service: 'SPT/Tushonka + Fika · TCP 6969, UDP 25565', status: 'running', friends: '3 friends', tcp: '6969', udp: '25565', target: '127.0.0.1' },
      { name: 'broken-share', label: 'broken-share', service: 'unreadable record', status: 'stopped', problem: 'share.json could not be parsed (record-invalid)' },
    ],
    sharesNote: 'An earlier move of the default identity into "legacy-fika" did not finish.',
    sharesMessage: 'Removed share "old-test": its invites no longer work.',
    adoptionPending: true,
    apps,
    pendingFriends: ['be83679794', 'c41d902a11'],
    friends: [
      { id: '0a1b2c3d4e', name: 'Alice', status: 'allowed', path: 'direct', rxBytes: 18432000, txBytes: 9421000 },
      { id: '5f6e7d8c9b', name: 'Bob', status: 'open', path: 'relayed', rxBytes: 512000, txBytes: 128000 },
      { id: '9988776655', name: 'Griefer', status: 'blocked' },
    ],
  },
  'join-rich': {
    seq: 3,
    theme,
    protocolSupported: true,
    protocolRegistered: true,
    invite: 'potato://join/tcAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8?v=1&app=factorio&tcp=&udp=34197',
    inviteFromLink: true,
    inviteSeq: 1,
    host: { phase: 'idle', message: 'waiting' },
    join: {
      phase: 'ready',
      run: 2,
      message: "waiting for the host. If they haven't let you in yet, tell them your ID: 0a1b2c3d4e",
      accessLabel: 'Factorio server address',
      access: '127.0.0.1:34197',
      accessHelp: 'In Factorio, choose Multiplayer -> Connect to address and paste this address.',
      launchApp: 'Factorio',
      launch: '',
      quality: 'direct · 18ms · UDP 34197: 1420 out, 1398 in, 3 dropped',
      qualityWarn: true,
    },
    launchError: "Couldn't start Factorio: executable not found at configured path.",
    joinRefusal: {
      code: 'port-busy',
      title: 'UDP port 34197 is already in use',
      message: 'Another program on this PC is already listening on 127.0.0.1:34197.',
      advice: 'Close any local Factorio server or other potato join using that port, then try again.',
      retry: true,
    },
    launcherServers: 2,
    launcherMessage: 'Found 2 potato servers in the SPT launcher.',
    shares: [],
    apps,
    pendingFriends: [],
    friends: [],
  },
};

scenarios['host-test'] = {
  ...scenarios['host-rich'],
  seq: 4,
  hostRefusal: null,
  host: { ...scenarios['host-rich'].host, message: 'connection test ready', selfTest: true, tcp: '23456', udp: '23456', target: '127.0.0.1' },
};
scenarios['join-test'] = {
  ...scenarios['join-rich'],
  seq: 5,
  joinRefusal: null,
  launchError: '',
  join: {
    ...scenarios['join-rich'].join,
    launchApp: '',
    selfTest: true,
    accessLabel: 'Test page (browser)',
    access: 'http://127.0.0.1:23456/',
    path: 'relayed',
    latencyMs: 87,
    testResult: 'TCP/HTTP failed (timed out) · UDP 0/20 received',
    testWarn: true,
    testMetrics: { tcpOk: false, tcpMs: 0, udpSent: 20, udpReceived: 0, udpBigOk: false, udpAvgMs: 0, udpJitterMs: 0 },
  },
};

let state = structuredClone(scenarios[scenario] || scenarios['host-idle']);
const listeners = new Map();
const calls = [];
let previewOverride = null;

function emit(name, data) {
  for (const fn of listeners.get(name) || []) fn({ data });
}

window.__testReady = false;
window.__test = {
  calls,
  getState: () => structuredClone(state),
  emitState(next) {
    state = structuredClone(next);
    emit('potato:state', structuredClone(state));
  },
  emitLog(entry) {
    emit('potato:log', entry);
  },
  setPreviewHandler(fn) {
    previewOverride = fn;
  },
};

export const Events = {
  On(name, fn) {
    if (!listeners.has(name)) listeners.set(name, []);
    listeners.get(name).push(fn);
  },
};

export const Call = {
  async ByName(name, ...args) {
    const short = name.split('.').pop();
    calls.push({ method: short, args: structuredClone(args) });
    if (short === 'State') return structuredClone(state);
    if (short === 'SetTheme') {
      state.theme = args[0];
      state.seq++;
      emit('potato:state', structuredClone(state));
      return null;
    }
    if (short === 'PreviewInvite') {
      const text = args[0] || '';
      if (previewOverride) return previewOverride(text);
      if (!text.trim()) return { text };
      return {
        text,
        hostID: '4f2a9c81e0',
        app: 'Factorio (candidate)',
        tcp: '-',
        udp: '34197',
        then: 'Copy address or press Launch Factorio once connected.',
        notes: ['UDP packets over 1232 bytes are dropped by the tunnel.'],
      };
    }
    if (short === 'RememberLog') return args[1];
    if (short === 'CheckLauncher') {
      if (scenario === 'host-rich' || scenario === 'join-rich') {
        emit('potato:log', { scope: 'host', run: 3, message: 'Hosting TCP 6969 and UDP 25565 on 127.0.0.1.' });
        emit('potato:log', { scope: 'join', run: 2, message: 'connection: direct to [address]:41641, 18ms' });
      }
      requestAnimationFrame(() => { window.__testReady = true; });
      return null;
    }
    return null;
  },
};
`

func startUIPreviewServer(t *testing.T) *httptest.Server {
	t.Helper()
	assets, err := fs.Sub(uiAssets, "assets")
	if err != nil {
		t.Fatalf("fs.Sub(assets): %v", err)
	}
	fileServer := http.FileServer(http.FS(assets))
	mux := http.NewServeMux()
	mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/wails/runtime.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write([]byte(mockWailsRuntimeJS))
	})
	mux.Handle("/", fileServer)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

type uiAuditReport struct {
	Overflow []string `json:"overflow"`
	Borders  []string `json:"borders"`
	Grid     []string `json:"grid"`
	Log      []string `json:"log"`
	Typo     []string `json:"typo"`
	Retro    []string `json:"retro"`
	Contrast []string `json:"contrast"`
}

const uiAuditExpr = `(() => {
  const report = { overflow: [], borders: [], grid: [], log: [], typo: [], retro: [], contrast: [] };
  const isVisible = (el) => {
    if (!el) return false;
    const cs = getComputedStyle(el);
    if (cs.display === 'none' || cs.visibility === 'hidden') return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };
  const px = (v) => parseFloat(v) || 0;
  // Colors mid-transition aren't anyone's choice: take the final ones.
  document.body.getBoundingClientRect();
  for (const a of document.getAnimations()) {
    try { a.finish(); } catch { a.cancel(); }
  }

  // Color parsing + alpha compositing for WCAG AA contrast checks.
  const parseColor = (str) => {
    if (!str || str === 'transparent') return null;
    let m = str.match(/^rgba?\(([^)]+)\)$/);
    if (m) {
      const p = m[1].split(',').map((s) => parseFloat(s.trim()));
      return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };
    }
    m = str.match(/^color\(srgb\s+([^\s]+)\s+([^\s]+)\s+([^\s/]+)(?:\s*\/\s*([^\s)]+))?\)$/);
    if (m) {
      return { r: parseFloat(m[1]) * 255, g: parseFloat(m[2]) * 255, b: parseFloat(m[3]) * 255, a: m[4] ? parseFloat(m[4]) : 1 };
    }
    return null;
  };
  const over = (fg, bg) => {
    const a = fg.a;
    return {
      r: fg.r * a + bg.r * (1 - a),
      g: fg.g * a + bg.g * (1 - a),
      b: fg.b * a + bg.b * (1 - a),
      a: 1,
    };
  };
  const lum = (c) => {
    const f = (v) => {
      const s = v / 255;
      return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
    };
    return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b);
  };
  const ratio = (c1, c2) => {
    const l1 = lum(c1);
    const l2 = lum(c2);
    return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
  };
  const bodyBg = parseColor(getComputedStyle(document.body).backgroundColor) || { r: 9, g: 7, b: 10, a: 1 };
  // The colors an element's text may have behind it: one, or one for each
  // end of the gradients under it.
  const effectiveBgs = (el) => {
    const chain = [];
    for (let cur = el; cur; cur = cur.parentElement) chain.push(cur);
    let accs = [bodyBg];
    for (let i = chain.length - 1; i >= 0; i--) {
      const cs = getComputedStyle(chain[i]);
      const bg = parseColor(cs.backgroundColor);
      if (bg && bg.a > 0) accs = accs.map((acc) => over(bg, acc));
      if (!cs.backgroundImage.includes('gradient')) continue;
      const stops = (cs.backgroundImage.match(/rgba?\([^)]+\)|color\([^)]+\)/g) || []).map(parseColor).filter(Boolean);
      if (stops.length === 0) continue;
      const next = new Map();
      for (const acc of accs) {
        for (const stop of stops) {
          const c = over(stop, acc);
          next.set([c.r, c.g, c.b].map(Math.round).join(), c);
        }
      }
      accs = [...next.values()];
    }
    return accs;
  };

  // 1. Horizontal overflow checks.
  const shell = document.querySelector('.shell');
  if (shell.scrollWidth > shell.clientWidth + 1) {
    report.overflow.push('.shell scrollWidth=' + shell.scrollWidth + ' clientWidth=' + shell.clientWidth);
  }
  const activeScreen = document.querySelector('.screen.active');
  const checkWithinParent = (el, label) => {
    if (!isVisible(el) || !el.parentElement) return;
    const r = el.getBoundingClientRect();
    const p = el.parentElement.getBoundingClientRect();
    if (r.right > p.right + 1.5 || r.left < p.left - 1.5) {
      report.overflow.push(label + ' rect=[' + r.left.toFixed(1) + '..' + r.right.toFixed(1) + '] outside parent [' + p.left.toFixed(1) + '..' + p.right.toFixed(1) + ']');
    }
  };
  for (const el of document.querySelectorAll('.panel, .detail-grid, button')) {
    if (isVisible(el)) checkWithinParent(el, el.tagName + (el.id ? '#' + el.id : '.' + el.className));
  }

  // 2. Panel and tab border checks.
  const theme = document.body.dataset.theme;
  const warningBar = document.getElementById('warningBar');
  const tabs = document.querySelector('.tabs');
  if (theme !== 'retro95') {
    const tcs = getComputedStyle(tabs);
    if (px(tcs.borderBottomWidth) <= 0) {
      report.borders.push('.tabs missing bottom border');
    }
    if (isVisible(warningBar) && px(tcs.borderTopWidth) <= 0) {
      report.borders.push('.tabs missing top border below visible #warningBar');
    }
    const stack = Array.from(activeScreen.children).filter(isVisible);
    for (let i = 1; i < stack.length; i++) {
      const prev = stack[i - 1].getBoundingClientRect();
      const curEl = stack[i];
      const cur = curEl.getBoundingClientRect();
      if (curEl.classList.contains('panel') && cur.top - prev.bottom >= 4) {
        if (px(getComputedStyle(curEl).borderTopWidth) <= 0) {
          report.borders.push('separated panel missing top border: ' + (curEl.id || curEl.className));
        }
      }
    }
  }
  for (const ref of document.querySelectorAll('.refusal-panel')) {
    if (!isVisible(ref)) continue;
    const cs = getComputedStyle(ref);
    for (const side of ['borderTopWidth', 'borderRightWidth', 'borderBottomWidth', 'borderLeftWidth']) {
      if (px(cs[side]) <= 0) report.borders.push(ref.id + ' missing ' + side);
    }
    const bc = parseColor(cs.borderTopColor);
    if (!bc || bc.r <= bc.g + 40 || bc.r <= bc.b + 40) {
      report.borders.push(ref.id + ' border color not danger red: ' + cs.borderTopColor);
    }
  }

  // 3. Detail-grid geometry & wide Status / Connection cells.
  for (const dg of activeScreen.querySelectorAll('.detail-grid')) {
    if (!isVisible(dg)) continue;
    const cells = Array.from(dg.querySelectorAll('.detail:not(.wide)')).filter(isVisible);
    if (cells.length === 3) {
      const rects = cells.map((c) => c.getBoundingClientRect());
      if (Math.abs(rects[0].top - rects[1].top) > 1.5 || Math.abs(rects[1].top - rects[2].top) > 1.5) {
        report.grid.push('detail cells wrapped across rows: tops=' + rects.map((r) => r.top.toFixed(1)).join(','));
      }
      if (px(getComputedStyle(cells[2]).borderRightWidth) > 0) {
        report.grid.push('3rd detail cell still has border-right');
      }
    }
    const dgr = dg.getBoundingClientRect();
    for (const wide of dg.querySelectorAll('.detail.wide')) {
      if (!isVisible(wide)) continue;
      const wr = wide.getBoundingClientRect();
      const wcs = getComputedStyle(wide);
      if (wr.width < dgr.width * 0.95) {
        report.grid.push('.detail.wide width ' + wr.width.toFixed(1) + ' < grid width ' + dgr.width.toFixed(1));
      }
      if (px(wcs.borderTopWidth) <= 0 || px(wcs.borderRightWidth) > 0) {
        report.grid.push('.detail.wide borderTop=' + wcs.borderTopWidth + ' borderRight=' + wcs.borderRightWidth);
      }
      const strong = wide.querySelector('strong');
      if (strong) {
        const scs = getComputedStyle(strong);
        if (scs.whiteSpace === 'nowrap') report.grid.push('.detail.wide strong has whiteSpace=nowrap');
        if (scs.userSelect !== 'text') report.grid.push('.detail.wide strong userSelect=' + scs.userSelect);
      }
    }
  }

  // 4. Expanded Signal log padding.
  const logPanel = document.querySelector('.log-panel');
  if (logPanel && logPanel.open) {
    const lpr = logPanel.getBoundingClientRect();
    const saveBtn = document.getElementById('saveReport');
    if (isVisible(saveBtn)) {
      const r = saveBtn.getBoundingClientRect();
      if (r.left - lpr.left < 10 || lpr.right - r.right < 10) {
        report.log.push('#saveReport inset too small: left=' + (r.left - lpr.left).toFixed(1) + ' right=' + (lpr.right - r.right).toFixed(1));
      }
    }
    const note = logPanel.querySelector(':scope > .microcopy');
    if (isVisible(note)) {
      const r = note.getBoundingClientRect();
      const ncs = getComputedStyle(note);
      const leftInset = (r.left - lpr.left) + px(ncs.paddingLeft);
      const rightInset = (lpr.right - r.right) + px(ncs.paddingRight);
      if (leftInset < 10 || rightInset < 10) {
        report.log.push('.log-panel>.microcopy text inset too small: left=' + leftInset.toFixed(1) + ' right=' + rightInset.toFixed(1));
      }
    }
  }

  // 5. Typography & input consistency.
  const bodyFont = getComputedStyle(document.body).fontFamily.split(',')[0].trim().replace(/["']/g, '').toLowerCase();
  for (const el of document.querySelectorAll('input, select, textarea, button')) {
    if (!isVisible(el)) continue;
    const f = getComputedStyle(el).fontFamily.split(',')[0].trim().replace(/["']/g, '').toLowerCase();
    if (f !== bodyFont) {
      report.typo.push(el.tagName + '#' + el.id + ' font=' + f + ' != body font=' + bodyFont);
    }
  }
  for (const el of document.querySelectorAll('.share-row strong, .friend-who strong, .refusal-change')) {
    if (!isVisible(el)) continue;
    if (px(getComputedStyle(el).fontSize) > 13) {
      report.typo.push(el.className + ' fontSize=' + getComputedStyle(el).fontSize);
    }
  }
  const renameInput = document.querySelector('.friend-name-input');
  if (isVisible(renameInput) && window.innerWidth >= 750) {
    const rw = renameInput.getBoundingClientRect().width;
    if (rw < 200) report.typo.push('.friend-name-input too narrow: ' + rw.toFixed(1));
  }

  // 6. Retro 95 specific checks.
  if (theme === 'retro95') {
    for (const el of document.querySelectorAll('input, textarea, .secret')) {
      if (!isVisible(el)) continue;
      const bg = getComputedStyle(el).backgroundColor;
      if (bg !== 'rgb(255, 255, 255)') {
        report.retro.push(el.tagName + '#' + el.id + ' bg=' + bg + ' want rgb(255,255,255)');
      }
    }
    const activeTab = document.querySelector('.tab.active');
    const hero = activeScreen.querySelector('.hero-panel');
    if (isVisible(activeTab) && isVisible(hero)) {
      const gap = hero.getBoundingClientRect().top - activeTab.getBoundingClientRect().bottom;
      if (gap > 2) {
        report.retro.push('.tab.active detached from .hero-panel by ' + gap.toFixed(1) + 'px');
      }
    }
  }

  // 7. WCAG AA contrast (>= 4.5:1) on key visible text controls & micro-labels.
  // It can't see the backdrop drawn behind translucent panels.
  const seen = new Set();
  const ownText = (el) => Array.from(el.childNodes).some((n) => n.nodeType === Node.TEXT_NODE && n.textContent.trim());
  for (const el of document.querySelectorAll('body *')) {
    if (['SCRIPT', 'STYLE', 'OPTION'].includes(el.tagName) || el.disabled) continue;
    if (!isVisible(el) || !(ownText(el) || (['INPUT', 'TEXTAREA'].includes(el.tagName) && el.value))) continue;
    {
      const sel = el.tagName.toLowerCase() + (el.id ? '#' + el.id : '') + Array.from(el.classList).map((c) => '.' + c).join('');
      const cs = getComputedStyle(el);
      const fg = parseColor(cs.color);
      if (!fg) {
        report.contrast.push(sel + ' color ' + cs.color + ' could not be read');
        continue;
      }
      for (let cur = el; cur; cur = cur.parentElement) fg.a *= parseFloat(getComputedStyle(cur).opacity);
      for (const bg of effectiveBgs(el)) {
        const compFg = fg.a < 1 ? over(fg, bg) : fg;
        const r = ratio(compFg, bg);
        if (r < 4.5 && !seen.has(sel)) {
          seen.add(sel);
          report.contrast.push(sel + ' contrast ' + r.toFixed(2) + ':1 (< 4.5) color=' + cs.color);
        }
      }
    }
  }

  return report;
})()`

func assertNoReportIssues(t *testing.T, label string, r uiAuditReport) {
	t.Helper()
	for name, list := range map[string][]string{
		"overflow": r.Overflow,
		"borders":  r.Borders,
		"grid":     r.Grid,
		"log":      r.Log,
		"typo":     r.Typo,
		"retro":    r.Retro,
		"contrast": r.Contrast,
	} {
		if len(list) > 0 {
			t.Errorf("%s [%s]: %s", label, name, strings.Join(list, "; "))
		}
	}
}

// mustShow fails unless the page took the theme and shows every selector:
// the audit only looks at what is there.
func mustShow(t *testing.T, b *cdpBrowser, label, theme string, selectors ...string) {
	t.Helper()
	list, err := json.Marshal(selectors)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Theme   string   `json:"theme"`
		Missing []string `json:"missing"`
		Log     string   `json:"log"`
	}
	b.eval(t, fmt.Sprintf(`(() => ({
		theme: document.body.dataset.theme,
		missing: %s.filter((sel) => !Array.from(document.querySelectorAll(sel)).some((el) => {
			const r = el.getBoundingClientRect();
			return getComputedStyle(el).visibility !== 'hidden' && r.width > 0 && r.height > 0;
		})),
		log: document.getElementById('logLines').textContent,
	}))()`, list), &got)
	if got.Theme != theme {
		t.Errorf("%s: theme %q, want %q", label, got.Theme, theme)
	}
	if len(got.Missing) > 0 {
		t.Errorf("%s: not shown: %s", label, strings.Join(got.Missing, ", "))
	}
	// app.js catches what its first render throws, and logs it.
	if !strings.Contains(got.Log, "backend state loaded") {
		t.Errorf("%s: the page didn't load its state: %s", label, got.Log)
	}
}

func TestCompanionUIBrowser(t *testing.T) {
	b := startCDPBrowser(t)
	srv := startUIPreviewServer(t)

	t.Run("LayoutAndThemes", func(t *testing.T) {
		themes := []string{"ditherfield", "ember", "dark", "retro95"}
		// The size the window opens at, a narrow tall one, and its smallest.
		viewports := []struct{ w, h int }{{960, 700}, {760, 800}, {560, 620}}

		for _, theme := range themes {
			for _, vp := range viewports {
				name := fmt.Sprintf("%s_%dx%d", theme, vp.w, vp.h)
				t.Run(name, func(t *testing.T) {
					b.setViewport(t, vp.w, vp.h)

					// 1. host-idle: open New share -> Custom ports, then Remove... form.
					b.navigate(t, fmt.Sprintf("%s/?theme=%s&scenario=host-idle", srv.URL, theme))
					b.eval(t, `(() => {
						document.getElementById('newShareToggle').click();
						const sel = document.getElementById('newShareApp');
						sel.value = 'custom';
						sel.dispatchEvent(new Event('change'));
						const rm = Array.from(document.querySelectorAll('#shareList button')).find((b) => b.textContent === 'Remove…');
						if (rm) rm.click();
					})()`, nil)
					mustShow(t, b, name+"/host-idle", theme, "#hostScreen .hero-panel", "#hostInvite", "#hostScreen .detail.wide",
						"#shareList .share-row", "#newShareForm", "#customPorts", ".share-action input")
					var rep uiAuditReport
					b.eval(t, uiAuditExpr, &rep)
					assertNoReportIssues(t, name+"/host-idle", rep)
					if errs := b.takeErrors(); len(errs) > 0 {
						t.Errorf("%s/host-idle runtime errors: %v", name, errs)
					}

					// 2. host-rich: open Rename on Alice and expand Signal log.
					b.navigate(t, fmt.Sprintf("%s/?theme=%s&scenario=host-rich", srv.URL, theme))
					b.eval(t, `(() => {
						const ren = document.querySelector('#friendsList button.rename');
						if (ren) ren.click();
						document.querySelector('.log-panel').open = true;
					})()`, nil)
					mustShow(t, b, name+"/host-rich", theme, "#warningBar", "#refusalPanel", "#audienceFriends", "#keepAccess",
						"#shareList .share-row", "#resumeAdoption", "#pendingFriends .friend-row", "#friendsList .friend-row",
						".friend-name-input", ".friend-status.blocked", "#saveReport", "#hostScreen .detail.wide")
					rep = uiAuditReport{}
					b.eval(t, uiAuditExpr, &rep)
					assertNoReportIssues(t, name+"/host-rich", rep)
					if errs := b.takeErrors(); len(errs) > 0 {
						t.Errorf("%s/host-rich runtime errors: %v", name, errs)
					}

					// 3. join-rich: expand Signal log and verify preview, refusal, launch divider, wide grid.
					b.navigate(t, fmt.Sprintf("%s/?theme=%s&scenario=join-rich", srv.URL, theme))
					b.eval(t, `document.querySelector('.log-panel').open = true`, nil)
					var previewReady bool
					b.eval(t, `new Promise((resolve) => setTimeout(() => resolve(!document.getElementById('invitePreview').hidden), 220))`, &previewReady)
					if !previewReady {
						t.Errorf("%s/join-rich: invite preview did not appear", name)
					}
					mustShow(t, b, name+"/join-rich", theme, "#joinRefusalPanel", "#retryJoin", "#launchRow", "#launchError",
						"#joinQualityRow", "#launcherPanel", "#accessHelp", "#saveReport", "#joinScreen .detail.wide")
					rep = uiAuditReport{}
					b.eval(t, uiAuditExpr, &rep)
					assertNoReportIssues(t, name+"/join-rich", rep)
					if errs := b.takeErrors(); len(errs) > 0 {
						t.Errorf("%s/join-rich runtime errors: %v", name, errs)
					}

					// 4. The connection test: hosting one, and joining one that failed.
					for _, sc := range []struct {
						name string
						show []string
					}{
						{"host-test", []string{"#hostTestBadge", "#friendsList .friend-row", "#pendingFriends .friend-row"}},
						{"join-test", []string{"#runSelfTest", "#testBadge", "#testMetrics .metric-chip", "#testSummary", "#joinPathBadge"}},
					} {
						b.navigate(t, fmt.Sprintf("%s/?theme=%s&scenario=%s", srv.URL, theme, sc.name))
						if sc.name == "join-test" {
							// Not hidden behind the preview's 150 ms.
							b.eval(t, `new Promise((r) => setTimeout(r, 220))`, nil)
						}
						label := name + "/" + sc.name
						mustShow(t, b, label, theme, sc.show...)
						rep = uiAuditReport{}
						b.eval(t, uiAuditExpr, &rep)
						assertNoReportIssues(t, label, rep)
						if errs := b.takeErrors(); len(errs) > 0 {
							t.Errorf("%s runtime errors: %v", label, errs)
						}
					}
				})
			}
		}
	})

	t.Run("Behavior", func(t *testing.T) {
		b.setViewport(t, 760, 800)

		t.Run("InvitePreviewBackspaceDoesNotDisableJoin", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-idle", srv.URL))
			var joinDisabled bool
			b.eval(t, `(async () => {
				document.getElementById('joinTab').click();
				const box = document.getElementById('inviteInput');
				const inv = 'potato://join/tcAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8?v=1&app=factorio&tcp=&udp=34197';
				box.value = inv;
				box.dispatchEvent(new Event('input'));
				await new Promise((r) => setTimeout(r, 250));
				if (document.getElementById('startJoin').disabled) {
					throw new Error('Join disabled before backspace test');
				}
				// Type one char then backspace back within 40ms (< 150ms debounce).
				box.value = inv + 'x';
				box.dispatchEvent(new Event('input'));
				await new Promise((r) => setTimeout(r, 40));
				box.value = inv;
				box.dispatchEvent(new Event('input'));
				await new Promise((r) => setTimeout(r, 250));
				// Backspacing took back the request for the text in between.
				if (window.__test.calls.some((c) => c.method === 'PreviewInvite' && c.args[0] === inv + 'x')) {
					throw new Error('the text in between was previewed');
				}
				return document.getElementById('startJoin').disabled || document.getElementById('invitePreview').hidden;
			})()`, &joinDisabled)
			if joinDisabled {
				t.Fatal("Join became disabled or preview disappeared after typing + backspacing within 150ms")
			}
			if errs := b.takeErrors(); len(errs) > 0 {
				t.Errorf("runtime errors: %v", errs)
			}
		})

		t.Run("RepeatedLinkClickRefillsBoxAndEnforcesSettleDelay", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-idle", srv.URL))
			var res struct {
				OnJoin          bool   `json:"onJoin"`
				BoxMatches      bool   `json:"boxMatches"`
				DisabledDuring  bool   `json:"disabledDuring"`
				IgnoredEarly    bool   `json:"ignoredEarly"`
				EnabledAfter    bool   `json:"enabledAfter"`
				CalledAfter     bool   `json:"calledAfter"`
				RefilledSecond  bool   `json:"refilledSecond"`
				SwitchedSecond  bool   `json:"switchedSecond"`
				CallsCountLabel string `json:"callsCountLabel"`
			}
			b.eval(t, `(async () => {
				const inv = 'potato://join/tcAAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8?v=1&app=factorio&tcp=&udp=34197';
				const base = window.__test.getState();
				window.__test.emitState({ ...base, seq: 2, invite: inv, inviteFromLink: true, inviteSeq: 1 });
				const onJoin = document.getElementById('joinScreen').classList.contains('active');
				const box = document.getElementById('inviteInput');
				const boxMatches = box.value === inv;
				// Wait for 150ms preview, still inside 1000ms joinSettleMs window.
				await new Promise((r) => setTimeout(r, 250));
				const startBtn = document.getElementById('startJoin');
				const disabledDuring = startBtn.disabled;
				const beforeEarly = window.__test.calls.filter((c) => c.method === 'StartJoin').length;
				startBtn.click();
				const ignoredEarly = window.__test.calls.filter((c) => c.method === 'StartJoin').length === beforeEarly;

				// Wait past joinSettleMs.
				await new Promise((r) => setTimeout(r, 900));
				const enabledAfter = !startBtn.disabled;
				startBtn.click();
				const calledAfter = window.__test.calls.filter((c) => c.method === 'StartJoin').length === beforeEarly + 1;

				// Switch back to Host and clear the box, then click the exact same link again.
				document.getElementById('hostTab').click();
				box.value = '';
				box.dispatchEvent(new Event('input'));
				window.__test.emitState({ ...base, seq: 3, invite: inv, inviteFromLink: true, inviteSeq: 2 });
				const switchedSecond = document.getElementById('joinScreen').classList.contains('active');
				const refilledSecond = box.value === inv;
				return { onJoin, boxMatches, disabledDuring, ignoredEarly, enabledAfter, calledAfter, refilledSecond, switchedSecond };
			})()`, &res)
			if !res.OnJoin || !res.BoxMatches || !res.DisabledDuring || !res.IgnoredEarly || !res.EnabledAfter || !res.CalledAfter || !res.SwitchedSecond || !res.RefilledSecond {
				t.Fatalf("unexpected repeated-link / settle behavior: %+v", res)
			}
			if errs := b.takeErrors(); len(errs) > 0 {
				t.Errorf("runtime errors: %v", errs)
			}
		})

		t.Run("DropGuardBlocksLinksAndFiles", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-idle", srv.URL))
			var res struct {
				BodyDropBlocked bool `json:"bodyDropBlocked"`
				BodyDragBlocked bool `json:"bodyDragBlocked"`
				FileDropBlocked bool `json:"fileDropBlocked"`
				TextDragAllowed bool `json:"textDragAllowed"`
			}
			b.eval(t, `(() => {
				document.getElementById('joinTab').click();
				const box = document.getElementById('inviteInput');
				const mk = (type, types) => {
					const ev = new Event(type, { bubbles: true, cancelable: true });
					Object.defineProperty(ev, 'dataTransfer', { value: { types, dropEffect: 'copy' } });
					return ev;
				};
				const bodyDrag = mk('dragover', ['text/uri-list']);
				document.body.dispatchEvent(bodyDrag);
				const bodyDrop = mk('drop', ['text/plain']);
				document.body.dispatchEvent(bodyDrop);
				const fileDrop = mk('drop', ['Files', 'text/plain']);
				box.dispatchEvent(fileDrop);
				const textDrag = mk('dragover', ['text/plain']);
				box.dispatchEvent(textDrag);
				return {
					bodyDragBlocked: bodyDrag.defaultPrevented,
					bodyDropBlocked: bodyDrop.defaultPrevented,
					fileDropBlocked: fileDrop.defaultPrevented,
					textDragAllowed: !textDrag.defaultPrevented,
				};
			})()`, &res)
			if !res.BodyDragBlocked || !res.BodyDropBlocked || !res.FileDropBlocked || !res.TextDragAllowed {
				t.Fatalf("drop guard failed: %+v", res)
			}
			if errs := b.takeErrors(); len(errs) > 0 {
				t.Errorf("runtime errors: %v", errs)
			}
		})

		t.Run("PendingFriendsPreservesFocusAcrossTicks", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-rich", srv.URL))
			var sameNode bool
			b.eval(t, `(async () => {
				await new Promise((r) => setTimeout(r, 1200)); // new requests take no clicks at first
				const btn = document.querySelector('#pendingFriends button');
				if (!btn) throw new Error('missing pending friend button');
				btn.focus();
				const st = window.__test.getState();
				window.__test.emitState({
					...st,
					seq: st.seq + 1,
					host: { ...st.host, message: 'hosting fika (updated tick)' },
				});
				return document.activeElement === btn;
			})()`, &sameNode)
			if !sameNode {
				t.Fatal("pending friend button lost focus across unrelated state tick")
			}
			if errs := b.takeErrors(); len(errs) > 0 {
				t.Errorf("runtime errors: %v", errs)
			}
		})

		// A request that appears where another button was doesn't take a
		// click meant for that button; one already there still does.
		t.Run("NewRequestWaitsBeforeItCanBeAllowed", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-rich", srv.URL))
			var res struct {
				OldReady   bool `json:"oldReady"`
				OldStays   bool `json:"oldStays"`
				NewWaits   bool `json:"newWaits"`
				MovedWaits bool `json:"movedWaits"`
				LaterReady bool `json:"laterReady"`
				Approved   int  `json:"approved"`
			}
			b.eval(t, `(async () => {
				const wait = (ms) => new Promise((r) => setTimeout(r, ms));
				const allow = (i) => document.querySelectorAll('#pendingFriends .friend-row')[i].querySelector('button');
				const pend = (ids) => {
					const st = window.__test.getState();
					window.__test.emitState({ ...st, seq: st.seq + 1, pendingFriends: ids });
				};
				const before = window.__test.getState().pendingFriends;
				await wait(1200);
				const oldReady = !allow(0).disabled;
				pend([...before, 'ffffffffff']);
				const oldStays = !allow(0).disabled;
				const newWaits = allow(2).disabled;
				allow(2).click();
				pend([...before.slice(1), 'ffffffffff']);
				const movedWaits = allow(0).disabled;
				allow(0).click();
				await wait(1200);
				const laterReady = !allow(0).disabled && !allow(1).disabled;
				const approved = window.__test.calls.filter((c) => c.method === 'ApproveFriend').length;
				return { oldReady, oldStays, newWaits, movedWaits, laterReady, approved };
			})()`, &res)
			if !res.OldReady || !res.OldStays || !res.NewWaits || !res.MovedWaits || !res.LaterReady || res.Approved != 0 {
				t.Fatalf("new requests: %+v", res)
			}
		})

		t.Run("HostConsoleHistoryKeepsTheDraft", func(t *testing.T) {
			b.navigate(t, fmt.Sprintf("%s/?theme=ditherfield&scenario=host-rich", srv.URL))
			var got []string
			b.eval(t, `(() => {
				const box = document.getElementById('hostCommand');
				const key = (k, o = {}) => { box.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true, ...o })); return box.value; };
				for (const c of ['list', 'help']) { box.value = c; key('Enter'); }
				box.value = 'kick al';
				return [key('ArrowUp', { isComposing: true }), key('ArrowUp'), key('ArrowUp'), key('ArrowUp'), key('ArrowDown'), key('ArrowDown')];
			})()`, &got)
			if want := []string{"kick al", "help", "list", "list", "help", "kick al"}; !slices.Equal(got, want) {
				t.Errorf("console showed %q, want %q", got, want)
			}
		})
	})
}
