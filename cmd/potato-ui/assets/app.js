// Nothing may be dropped on the window but text into the invite box: a
// link dropped anywhere else would replace this page with the linked one,
// which would then hear everything the backend sends the page, and a file
// dropped even on the box would open in its place. Capturing both events
// first, on the window, keeps any element from letting a drop through.
// This runs before anything else, so nothing loads unguarded.
for (const type of ['dragover', 'drop']) {
  window.addEventListener(type, (event) => {
    const files = Array.from(event.dataTransfer?.types ?? []).includes('Files');
    if (!files && event.target instanceof HTMLTextAreaElement && event.target.id === 'inviteInput') return;
    if (event.type === 'dragover' && event.dataTransfer) event.dataTransfer.dropEffect = 'none';
    event.preventDefault();
    event.stopPropagation();
  }, true);
}

const runtime = await import('/wails/runtime.js');

const api = {
  State: (...args) => runtime.Call.ByName('main.PotatoService.State', ...args),
  StartHost: (...args) => runtime.Call.ByName('main.PotatoService.StartHost', ...args),
  StartTestHost: (...args) => runtime.Call.ByName('main.PotatoService.StartTestHost', ...args),
  StopHost: (...args) => runtime.Call.ByName('main.PotatoService.StopHost', ...args),
  StartJoin: (...args) => runtime.Call.ByName('main.PotatoService.StartJoin', ...args),
  StopJoin: (...args) => runtime.Call.ByName('main.PotatoService.StopJoin', ...args),
  SetTheme: (...args) => runtime.Call.ByName('main.PotatoService.SetTheme', ...args),
  RegisterProtocol: (...args) => runtime.Call.ByName('main.PotatoService.RegisterProtocol', ...args),
  UnregisterProtocol: (...args) => runtime.Call.ByName('main.PotatoService.UnregisterProtocol', ...args),
  CopyText: (...args) => runtime.Call.ByName('main.PotatoService.CopyText', ...args),
  SendHostCommand: (...args) => runtime.Call.ByName('main.PotatoService.SendHostCommand', ...args),
  ApproveFriend: (...args) => runtime.Call.ByName('main.PotatoService.ApproveFriend', ...args),
  DenyFriend: (...args) => runtime.Call.ByName('main.PotatoService.DenyFriend', ...args),
  KickFriend: (...args) => runtime.Call.ByName('main.PotatoService.KickFriend', ...args),
  RenameFriend: (...args) => runtime.Call.ByName('main.PotatoService.RenameFriend', ...args),
  PreviewInvite: (...args) => runtime.Call.ByName('main.PotatoService.PreviewInvite', ...args),
  KeepAccessAndStart: (...args) => runtime.Call.ByName('main.PotatoService.KeepAccessAndStart', ...args),
  StartAdoptedShare: (...args) => runtime.Call.ByName('main.PotatoService.StartAdoptedShare', ...args),
  DismissRefusal: (...args) => runtime.Call.ByName('main.PotatoService.DismissRefusal', ...args),
  RetryJoin: (...args) => runtime.Call.ByName('main.PotatoService.RetryJoin', ...args),
  LaunchGame: (...args) => runtime.Call.ByName('main.PotatoService.LaunchGame', ...args),
  ChooseProgram: (...args) => runtime.Call.ByName('main.PotatoService.ChooseProgram', ...args),
  RunSelfTest: (...args) => runtime.Call.ByName('main.PotatoService.RunSelfTest', ...args),
  SaveFieldReport: (...args) => runtime.Call.ByName('main.PotatoService.SaveFieldReport', ...args),
  CheckLauncher: (...args) => runtime.Call.ByName('main.PotatoService.CheckLauncher', ...args),
  RemoveLauncherServers: (...args) => runtime.Call.ByName('main.PotatoService.RemoveLauncherServers', ...args),
  RememberLog: (...args) => runtime.Call.ByName('main.PotatoService.RememberLog', ...args),
  DismissJoinRefusal: (...args) => runtime.Call.ByName('main.PotatoService.DismissJoinRefusal', ...args),
  RefreshShares: (...args) => runtime.Call.ByName('main.PotatoService.RefreshShares', ...args),
  CreateCustomShare: (...args) => runtime.Call.ByName('main.PotatoService.CreateCustomShare', ...args),
  RemoveShare: (...args) => runtime.Call.ByName('main.PotatoService.RemoveShare', ...args),
  AdoptShare: (...args) => runtime.Call.ByName('main.PotatoService.AdoptShare', ...args),
  ResumeAdoption: (...args) => runtime.Call.ByName('main.PotatoService.ResumeAdoption', ...args),
  SelectShare: (...args) => runtime.Call.ByName('main.PotatoService.SelectShare', ...args),
  CreateShare: (...args) => runtime.Call.ByName('main.PotatoService.CreateShare', ...args),
};

const $ = (id) => document.getElementById(id);

const els = {
  backdrop: $('backdrop'),
  themeSelect: $('themeSelect'),
  warningBar: $('warningBar'),
  hostTab: $('hostTab'),
  joinTab: $('joinTab'),
  hostScreen: $('hostScreen'),
  joinScreen: $('joinScreen'),
  hostDot: $('hostDot'),
  hostPhase: $('hostPhase'),
  hostTestBadge: $('hostTestBadge'),
  hostTitle: $('hostTitle'),
  hostCopy: $('hostCopy'),
  hostMessage: $('hostMessage'),
  startHost: $('startHost'),
  startTestHost: $('startTestHost'),
  stopHost: $('stopHost'),
  hostShare: $('hostShare'),
  sharesPanel: $('sharesPanel'),
  refusalPanel: $('refusalPanel'),
  refusalTitle: $('refusalTitle'),
  refusalMessage: $('refusalMessage'),
  refusalAdvice: $('refusalAdvice'),
  refusalAudience: $('refusalAudience'),
  audienceShare: $('audienceShare'),
  audienceRecorded: $('audienceRecorded'),
  audienceRequested: $('audienceRequested'),
  audienceWho: $('audienceWho'),
  audienceFriends: $('audienceFriends'),
  audienceBlocked: $('audienceBlocked'),
  keepAccess: $('keepAccess'),
  startAdopted: $('startAdopted'),
  dismissRefusal: $('dismissRefusal'),
  separateShare: $('separateShare'),
  chooseShare: $('chooseShare'),
  newShareNote: $('newShareNote'),
  shareList: $('shareList'),
  sharesLoading: $('sharesLoading'),
  sharesError: $('sharesError'),
  sharesNote: $('sharesNote'),
  sharesMessage: $('sharesMessage'),
  resumeAdoption: $('resumeAdoption'),
  refreshShares: $('refreshShares'),
  newShareToggle: $('newShareToggle'),
  newShareForm: $('newShareForm'),
  newShareName: $('newShareName'),
  newShareApp: $('newShareApp'),
  customPorts: $('customPorts'),
  newShareTCP: $('newShareTCP'),
  newShareUDP: $('newShareUDP'),
  newShareTarget: $('newShareTarget'),
  createShare: $('createShare'),
  cancelNewShare: $('cancelNewShare'),
  hostTCP: $('hostTCP'),
  hostUDP: $('hostUDP'),
  hostTarget: $('hostTarget'),
  hostInvite: $('hostInvite'),
  copyInvite: $('copyInvite'),
  copyInviteStatus: $('copyInviteStatus'),
  pendingPanel: $('pendingPanel'),
  pendingFriends: $('pendingFriends'),
  friendsPanel: $('friendsPanel'),
  friendsPanelLabel: $('friendsPanelLabel'),
  friendsPanelNote: $('friendsPanelNote'),
  friendsList: $('friendsList'),
  hostCommand: $('hostCommand'),
  sendHostCommand: $('sendHostCommand'),
  joinDot: $('joinDot'),
  joinPhase: $('joinPhase'),
  joinMessage: $('joinMessage'),
  joinQualityRow: $('joinQualityRow'),
  joinPathBadge: $('joinPathBadge'),
  joinQuality: $('joinQuality'),
  latencySpark: $('latencySpark'),
  joinRefusalPanel: $('joinRefusalPanel'),
  joinRefusalTitle: $('joinRefusalTitle'),
  joinRefusalMessage: $('joinRefusalMessage'),
  joinRefusalAdvice: $('joinRefusalAdvice'),
  retryJoin: $('retryJoin'),
  dismissJoinRefusal: $('dismissJoinRefusal'),
  linkBadge: $('linkBadge'),
  inviteInput: $('inviteInput'),
  startJoin: $('startJoin'),
  stopJoin: $('stopJoin'),
  joinTCP: $('joinTCP'),
  joinUDP: $('joinUDP'),
  invitePreview: $('invitePreview'),
  accessLabel: $('accessLabel'),
  accessAddress: $('accessAddress'),
  accessHelp: $('accessHelp'),
  launchRow: $('launchRow'),
  launchGame: $('launchGame'),
  chooseProgram: $('chooseProgram'),
  launchNote: $('launchNote'),
  launchError: $('launchError'),
  testRow: $('testRow'),
  runSelfTest: $('runSelfTest'),
  testNote: $('testNote'),
  testResult: $('testResult'),
  testBadge: $('testBadge'),
  testMetrics: $('testMetrics'),
  testSummary: $('testSummary'),
  testError: $('testError'),
  launcherPanel: $('launcherPanel'),
  launcherNote: $('launcherNote'),
  removeLauncherServers: $('removeLauncherServers'),
  launcherMessage: $('launcherMessage'),
  launcherError: $('launcherError'),
  copyAccess: $('copyAccess'),
  copyAccessStatus: $('copyAccessStatus'),
  protocolStatus: $('protocolStatus'),
  registerProtocol: $('registerProtocol'),
  unregisterProtocol: $('unregisterProtocol'),
  logLines: $('logLines'),
  saveReport: $('saveReport'),
};

let currentState = null;
let lastAutoInvite = -1;
let lastStateInvite = null;
let lastInviteSeq = -1;
// lastSeq is the newest state's number: states are sent as they're
// taken, but one can overtake another on the way, and an older one must
// not undo a newer one.
let lastSeq = 0;
function newer(state) {
  if ((state.seq || 0) < lastSeq) return false;
  lastSeq = state.seq || 0;
  return true;
}
// A link that arrives replaces the box, and so what Join joins. A click
// already on its way to Join was meant for the old text: Join waits
// joinSettleMs after a link before it takes a click.
const joinSettleMs = 1000;
let inviteArrivedAt = -Infinity;
const joinSettling = () => performance.now() - inviteArrivedAt < joinSettleMs;
let paintedTheme = '';
let logCount = 0;

function setText(el, value) {
  const next = value ?? '';
  if (el.textContent !== next) el.textContent = next;
}

function setHidden(el, hidden) {
  const next = Boolean(hidden);
  if (el.hidden !== next) el.hidden = next;
}

function activePhase(phase) {
  return phase === 'starting' || phase === 'ready' || phase === 'stopping';
}

function setScreen(name) {
  const host = name === 'host';
  els.hostScreen.classList.toggle('active', host);
  els.joinScreen.classList.toggle('active', !host);
  els.hostTab.classList.toggle('active', host);
  els.joinTab.classList.toggle('active', !host);
  els.hostTab.setAttribute('aria-selected', String(host));
  els.joinTab.setAttribute('aria-selected', String(!host));
}

els.hostTab.addEventListener('click', () => setScreen('host'));
els.joinTab.addEventListener('click', () => setScreen('join'));
window.addEventListener('keydown', (event) => {
  // The digit row only: Alt with the numeric keypad types characters.
  if (event.altKey && !event.ctrlKey && !event.metaKey) {
    if (event.code === 'Digit1') {
      event.preventDefault();
      setScreen('host');
    } else if (event.code === 'Digit2') {
      event.preventDefault();
      setScreen('join');
    }
  }
});
for (const [tab, other] of [[els.hostTab, els.joinTab], [els.joinTab, els.hostTab]]) {
  tab.addEventListener('keydown', (event) => {
    if (event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
      event.preventDefault();
      other.focus();
      other.click();
    }
  });
}

// appendLog adds a line to the log. run is the session that logged it:
// each host or join process the window starts has its own, so lines from
// one that has ended stay apart from the next one's.
function appendLog(scope, message, run) {
  const line = document.createElement('div');
  line.className = 'log-line';
  const scopeEl = document.createElement('span');
  scopeEl.className = 'log-scope';
  scopeEl.textContent = run ? `${scope} #${run}` : scope;
  if (run) scopeEl.title = `${scope} session ${run}`;
  const text = document.createElement('span');
  text.textContent = message;
  line.append(scopeEl, text);
  els.logLines.prepend(line);
  logCount++;
  while (logCount > 80 && els.logLines.lastElementChild) {
    els.logLines.lastElementChild.remove();
    logCount--;
  }
}

function errorText(err) {
  if (!err) return 'unknown error';
  return err.message || String(err);
}

async function runAction(action, failureScope) {
  try {
    await action();
  } catch (err) {
    await logError(failureScope, err);
  }
}

// logError logs why something failed. The backend keeps the line for a
// field-test report and hides user names in it, as in every log line.
async function logError(scope, err) {
  let text = errorText(err);
  try {
    text = await api.RememberLog(scope, text);
  } catch {
    // The backend is gone; the line can't reach a report either way.
  }
  appendLog(scope, text);
}

function tunnelElements(prefix) {
  return prefix === 'host'
    ? { dot: els.hostDot, phase: els.hostPhase, message: els.hostMessage }
    : { dot: els.joinDot, phase: els.joinPhase, message: els.joinMessage };
}

function renderTunnel(prefix, tunnel) {
  const parts = tunnelElements(prefix);
  parts.dot.className = `status-dot ${tunnel.phase || 'idle'}`;
  // The session number matches its lines in the log.
  parts.phase.textContent = (tunnel.phase || 'idle') + (tunnel.run ? ` #${tunnel.run}` : '');
  parts.message.textContent = tunnel.message || 'waiting';
}

function setSecret(el, value, emptyText) {
  el.textContent = value || emptyText;
  el.classList.toggle('empty', !value);
  el.title = value || '';
}


// The invite preview always describes the exact text in the invite box:
// the backend resolves it with the same plan `potato join` follows, and
// each answer carries the text it describes. Join stays disabled until the
// box's current text has been previewed, so nothing is joined unseen.
let invitePreview = null; // the last answer, for invitePreview.text
let pendingText = null; // text whose answer is awaited
let previewTimer = 0;
let previewSeq = 0;

function currentPreview() {
  return invitePreview && invitePreview.text === els.inviteInput.value ? invitePreview : null;
}

// renderJoinRefusal shows why potato refused the last join, while the
// invite box still holds that invite: the panel, and Try again, are
// about that invite and no other.
// renderQuality shows the join's latest connection report: path, ping
// and each UDP port's packets, with a warning colour when packets were
// dropped.
let latencyRun = 0;
let latencyHistory = [];
let lastQualitySampleKey = '';
let lastSparkPaintKey = '';

function paintLatencySpark(history, warn) {
  const canvas = els.latencySpark;
  const dpr = Math.min(2, window.devicePixelRatio || 1);
  const w = 96;
  const h = 20;
  if (canvas.width !== w * dpr || canvas.height !== h * dpr) {
    canvas.width = w * dpr;
    canvas.height = h * dpr;
  }
  const ctx = canvas.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, w, h);
  if (history.length < 2) return;

  const styles = getComputedStyle(document.body);
  const stroke = styles.getPropertyValue(warn ? '--warning' : '--success').trim() || '#8ce8a2';
  let min = Math.min(...history);
  let max = Math.max(...history);
  if (max - min < 6) {
    const mid = (max + min) / 2;
    min = Math.max(0, mid - 3);
    max = mid + 3;
  }
  const padX = 2;
  const padY = 3;
  const spanX = w - padX * 2;
  const spanY = h - padY * 2;
  const pts = history.map((v, i) => [
    padX + (i / (history.length - 1)) * spanX,
    padY + (1 - (v - min) / (max - min)) * spanY,
  ]);

  ctx.beginPath();
  ctx.moveTo(pts[0][0], h);
  for (const [x, y] of pts) ctx.lineTo(x, y);
  ctx.lineTo(pts[pts.length - 1][0], h);
  ctx.closePath();
  ctx.globalAlpha = 0.16;
  ctx.fillStyle = stroke;
  ctx.fill();

  ctx.globalAlpha = 1;
  ctx.beginPath();
  ctx.moveTo(pts[0][0], pts[0][1]);
  for (let i = 1; i < pts.length; i++) ctx.lineTo(pts[i][0], pts[i][1]);
  ctx.strokeStyle = stroke;
  ctx.lineWidth = 1.5;
  ctx.lineJoin = 'round';
  ctx.lineCap = 'round';
  ctx.stroke();

  const [lx, ly] = pts[pts.length - 1];
  ctx.beginPath();
  ctx.arc(lx, ly, 2.1, 0, Math.PI * 2);
  ctx.fillStyle = stroke;
  ctx.fill();
}

function renderQuality(join) {
  const shown = join.phase === 'ready' && !!join.quality;
  setHidden(els.joinQualityRow, !shown);
  if (!shown) {
    setText(els.joinQuality, '');
    setHidden(els.joinPathBadge, true);
    setHidden(els.latencySpark, true);
    if (!activePhase(join.phase)) {
      latencyRun = 0;
      latencyHistory = [];
      lastQualitySampleKey = '';
      lastSparkPaintKey = '';
    }
    return;
  }
  setText(els.joinQuality, join.quality);
  els.joinQuality.classList.toggle('warning-text', !!join.qualityWarn);

  const path = join.path || '';
  const hasPath = path === 'direct' || path === 'relayed';
  setHidden(els.joinPathBadge, !hasPath);
  if (hasPath) {
    setText(els.joinPathBadge, path);
    els.joinPathBadge.classList.toggle('direct', path === 'direct');
    els.joinPathBadge.classList.toggle('relayed', path === 'relayed');
  }

  const run = join.run || 0;
  if (run !== latencyRun) {
    latencyRun = run;
    latencyHistory = [];
    lastQualitySampleKey = '';
    lastSparkPaintKey = '';
  }
  const sampleKey = `${run}:${join.quality}`;
  if ((join.latencyMs || 0) > 0 && sampleKey !== lastQualitySampleKey) {
    lastQualitySampleKey = sampleKey;
    latencyHistory.push(join.latencyMs);
    if (latencyHistory.length > 24) latencyHistory.shift();
  }
  const showSpark = latencyHistory.length >= 2 && document.body.dataset.theme !== 'retro95';
  setHidden(els.latencySpark, !showSpark);
  if (showSpark) {
    const paintKey = `${document.body.dataset.theme || 'ditherfield'}:${latencyHistory.join(',')}:${!!join.qualityWarn}`;
    if (paintKey !== lastSparkPaintKey) {
      lastSparkPaintKey = paintKey;
      paintLatencySpark(latencyHistory, !!join.qualityWarn);
    }
  }
}

// byteSize says n bytes for people: 1.2 MB. The unit is picked after
// rounding, so 999,950 bytes is 1.0 MB, not 1000 KB.
function byteSize(n) {
  if (n < 1000) return n === 1 ? '1 byte' : `${n} bytes`;
  const units = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1000;
  let i = 0;
  const shown = (x) => Number(x.toFixed(x < 10 ? 1 : 0));
  while (shown(v) >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  return `${v.toFixed(shown(v) < 10 ? 1 : 0)} ${units[i]}`;
}

function metricChip(label, tone = '') {
  const chip = document.createElement('span');
  chip.className = tone ? `metric-chip ${tone}` : 'metric-chip';
  chip.textContent = label;
  return chip;
}

let lastTestMetricsKey = '';

function renderSelfTest(state) {
  const j = state.join || {};
  setHidden(els.testRow, !(j.phase === 'ready' && j.selfTest));
  if (els.testRow.hidden) return;
  els.runSelfTest.disabled = !!state.testBusy;
  setText(
    els.runSelfTest,
    state.testBusy ? 'Running test…' : (j.testResult ? 'Run test again' : 'Run connection test'),
  );
  const hasResult = !!j.testResult;
  const warn = !!j.testWarn;
  els.testResult.classList.toggle('ok', hasResult && !warn);
  els.testResult.classList.toggle('warn', hasResult && warn);
  els.testResult.classList.toggle('busy', !!state.testBusy);
  setText(els.testBadge, warn ? 'Check' : 'Pass');

  const m = j.testMetrics;
  const mKey = m ? JSON.stringify(m) : '';
  if (mKey !== lastTestMetricsKey) {
    lastTestMetricsKey = mKey;
    els.testMetrics.textContent = '';
    if (m) {
      els.testMetrics.append(
        metricChip(m.tcpOk ? `TCP ${m.tcpMs} ms` : 'TCP FAIL', m.tcpOk ? 'ok' : 'warn'),
        metricChip(`UDP ${m.udpReceived}/${m.udpSent}`, m.udpSent > 0 && m.udpReceived === m.udpSent ? 'ok' : 'warn'),
      );
      if (m.udpReceived > 0) {
        els.testMetrics.append(
          metricChip(`AVG ${m.udpAvgMs} ms`, 'ok'),
          metricChip(`JITTER ${m.udpJitterMs} ms`, 'ok'),
          metricChip(m.udpBigOk ? '1000B OK' : '1000B DROP', m.udpBigOk ? 'ok' : 'warn'),
        );
      }
    }
  }
  setHidden(els.testMetrics, !m);
  // The chips say it all for a pass; a failure's reason is in the text.
  setHidden(els.testSummary, !hasResult || (Boolean(m) && !warn));
  setText(els.testSummary, j.testResult || '');
  setHidden(els.testResult, !hasResult);
  setText(els.testError, state.testError || '');
  setHidden(els.testError, !state.testError);
}

// renderLaunch offers to start the invite's game once the join forwards,
// for a game potato can start. Errors may name files: they show here, not
// in the log.
function renderLaunch(state) {
  const j = state.join || {};
  const game = j.launchApp || '';
  els.launchRow.hidden = !(j.phase === 'ready' && game);
  if (els.launchRow.hidden) return;
  const running = j.launch === 'started';
  els.launchGame.textContent = `Launch ${game}`;
  els.launchGame.disabled = state.launchBusy || running;
  els.chooseProgram.disabled = state.launchBusy;
  els.launchNote.textContent = running
    ? `${game} is running. Closing it ends this join; Stop leaves it running.`
    : `Starts ${game} connected to this address. The first time, potato asks which program to run.`;
  els.launchError.textContent = state.launchError || '';
  els.launchError.hidden = !state.launchError;
}

// renderLauncherCleanup offers to take potato's servers out of the SPT
// launcher, only while it holds some or a removal just reported. Errors
// may name files: they show here, not in the log.
function renderLauncherCleanup(state) {
  const count = state.launcherServers || 0;
  els.launcherPanel.hidden = !count && !state.launcherMessage && !state.launcherError;
  if (els.launcherPanel.hidden) return;
  const joining = activePhase(state.join?.phase);
  els.launcherNote.hidden = !count;
  els.launcherNote.textContent = (count === 1
    ? `Your SPT launcher lists a server potato added for a join. Remove it once you're done with that host; joining it adds the server again.`
    : `Your SPT launcher lists ${count} servers potato added for joins. Remove them once you're done with those hosts; joining one adds its server again.`)
    + (joining ? ' Stop joining first.' : '');
  els.removeLauncherServers.hidden = !count;
  els.removeLauncherServers.disabled = !!state.launcherBusy || joining;
  els.launcherMessage.textContent = state.launcherMessage || '';
  els.launcherMessage.hidden = !state.launcherMessage;
  els.launcherError.textContent = state.launcherError || '';
  els.launcherError.hidden = !state.launcherError;
}

function renderJoinRefusal() {
  const ref = currentState?.joinRefusal;
  const shown = Boolean(ref) && els.inviteInput.value === (currentState?.invite || '');
  els.joinRefusalPanel.hidden = !shown;
  if (!shown) return;
  els.joinRefusalTitle.textContent = ref.title;
  els.joinRefusalMessage.textContent = ref.message;
  els.joinRefusalAdvice.textContent = ref.advice || '';
  els.joinRefusalAdvice.hidden = !ref.advice;
  els.retryJoin.hidden = !ref.retry;
  els.retryJoin.disabled = activePhase(currentState?.join?.phase);
}

function updateJoinControls() {
  const preview = currentPreview();
  const text = els.inviteInput.value;
  els.startJoin.disabled = activePhase(currentState?.join?.phase) || !!currentState?.launcherBusy
    || !text.trim() || !preview || Boolean(preview.error) || joinSettling();
  // The badge vouches for the box's text only while it is the clicked link.
  els.linkBadge.hidden = !(currentState?.inviteFromLink && text === (currentState?.invite || ''));
}

// renderInvitePreview shows the preview for the box's text, or nothing
// while it is being worked out. Text only: nothing from an invite is ever
// parsed as markup.
function renderInvitePreview() {
  const preview = currentPreview();
  const rows = [];
  if (preview?.error) rows.push(["Can't join", preview.error, 'note']);
  if (preview?.hostID) rows.push(['Host ID', preview.hostID, '']);
  if (preview?.app) rows.push(['App', preview.app, '']);
  if (preview?.then) rows.push(['Then', preview.then, '']);
  for (const note of preview?.notes || []) rows.push(['Note', note, 'note']);
  els.invitePreview.textContent = '';
  for (const [label, value, cls] of rows) {
    const line = document.createElement('p');
    if (cls) line.className = cls;
    const name = document.createElement('span');
    name.textContent = `${label}: `;
    line.append(name, document.createTextNode(value));
    els.invitePreview.append(line);
  }
  els.invitePreview.hidden = rows.length === 0;
  els.joinTCP.textContent = preview?.tcp || '—';
  els.joinUDP.textContent = preview?.udp || '—';
  updateJoinControls();
}

// requestPreview asks for the box's text to be previewed, shortly after
// typing stops. It is called on every state update too, so it only starts
// a request when the text changed: frequent updates must not keep putting
// one off. Answers for older text are dropped.
function requestPreview(immediate = false) {
  renderInvitePreview();
  const text = els.inviteInput.value;
  const shown = currentPreview();
  if (shown && !shown.retry) {
    // Backspacing back to already-previewed text must cancel any queued
    // or in-flight request for intermediate text, so it can't overwrite
    // the valid preview when it settles.
    window.clearTimeout(previewTimer);
    pendingText = null;
    previewSeq++;
    return;
  }
  if (text === pendingText && !immediate) return;
  window.clearTimeout(previewTimer);
  pendingText = text;
  previewTimer = window.setTimeout(async () => {
    const seq = ++previewSeq;
    let preview;
    try {
      preview = await api.PreviewInvite(text);
      if (preview?.text !== text) {
        // Text that doesn't survive the trip (half a character, say)
        // would never match the box; say so instead of waiting forever.
        preview = { text, error: "this text contains characters potato can't read; paste the invite again" };
      }
    } catch (err) {
      // The call itself failed: show why, and try again on the next update.
      preview = { text, error: `couldn't check this invite: ${err?.message || err}`, retry: true };
    }
    if (pendingText === text) pendingText = null;
    if (seq !== previewSeq || text !== els.inviteInput.value) return;
    invitePreview = preview;
    renderInvitePreview();
  }, immediate ? 0 : 150);
}

// renderPendingFriends shows host session run's pending requests. Their
// answers name that session, so a click that lands after it ended isn't
// sent to the next one, which may be another share.
// pendingShown is the list the pending rows were built for: they're built
// again only when it changes, so a state update doesn't take away a
// button's focus or the pause after a click. answering holds the friends
// whose answer is on its way, so rebuilt rows don't send it twice.
let pendingShown = '';
const answering = new Set();
// A request can arrive, or move up the list, under a pointer that is on
// its way to another button. Its answers wait pendingSettleMs first, so
// that click doesn't let a stranger in. pendingRows is the requests by
// position, and pendingSince when each got to where it is.
const pendingSettleMs = 1000;
let pendingRows = [];
const pendingSince = new Map();

function renderPendingFriends(ids, run) {
  els.pendingPanel.hidden = !ids || ids.length === 0;
  const shown = JSON.stringify([run, ids || []]);
  if (shown === pendingShown) return;
  pendingShown = shown;
  const now = performance.now();
  const keys = (ids || []).map((id) => `${run}:${id}`);
  keys.forEach((key, i) => {
    if (pendingRows[i] !== key) pendingSince.set(key, now);
  });
  for (const key of [...pendingSince.keys()]) {
    if (!keys.includes(key)) pendingSince.delete(key);
  }
  pendingRows = keys;
  els.pendingFriends.textContent = '';
  for (const id of ids || []) {
    const row = document.createElement('div');
    row.className = 'friend-row';
    const label = document.createElement('code');
    label.textContent = id;
    const actions = document.createElement('div');
    actions.className = 'friend-actions';
    const allow = document.createElement('button');
    allow.type = 'button';
    allow.className = 'primary small';
    allow.textContent = 'Allow';
    // potato answers within moments, but can take longer: don't send the
    // same answer twice meanwhile.
    const key = `${run}:${id}`;
    const answer = (call) => async () => {
      if (answering.has(key)) return;
      answering.add(key);
      allow.disabled = deny.disabled = true;
      try {
        await runAction(call, 'host');
      } finally {
        answering.delete(key);
        allow.disabled = deny.disabled = false;
        // Rows rebuilt meanwhile were built with this answer on its way:
        // build them again, so a failed answer can be given again.
        pendingShown = '';
        if (currentState) renderPendingFriends(currentState.pendingFriends || [], currentState.host?.run || 0);
      }
    };
    allow.addEventListener('click', answer(() => api.ApproveFriend(run, id)));
    const deny = document.createElement('button');
    deny.type = 'button';
    deny.className = 'small';
    deny.textContent = 'Deny';
    deny.addEventListener('click', answer(() => api.DenyFriend(run, id)));
    const settle = pendingSince.get(key) + pendingSettleMs - now;
    allow.disabled = deny.disabled = answering.has(key) || settle > 0;
    if (settle > 0) {
      window.setTimeout(() => { allow.disabled = deny.disabled = answering.has(key); }, settle);
    }
    actions.append(allow, deny);
    row.append(label, actions);
    els.pendingFriends.append(row);
  }
}

const friendStatus = {
  allowed: 'allowed',
  blocked: 'blocked',
  open: 'let in by -open, this run only',
};

// renaming is the friend whose name is being typed: the host session and
// ID, and whether Save is under way. While it lasts the list isn't
// rebuilt, so the field keeps its caret, selection and any IME input.
let renaming = null; // { run, id, saving }

function friendRow(id) {
  for (const row of els.friendsList.children) {
    if (row.dataset.friend === id) return row;
  }
  return null;
}

// endRename stops renaming, shows the current list, and puts focus back
// on that friend's Rename button.
function endRename() {
  const id = renaming?.id;
  renaming = null;
  friendsShown = ''; // the renamed row is a field: build it again
  render(currentState);
  friendRow(id)?.querySelector('.rename')?.focus();
}

// friendsShown is what the friends list was last built from: the host
// session and each friend's ID, status and name. When only traffic
// changed (potato's peers report every 30 seconds), the rows stay, so
// focus and a pending action's disabled buttons stay too.
let friendsShown = '';

function trafficText(friend) {
  return friend.path ? `${friend.path} · received ${byteSize(friend.rxBytes || 0)}, sent ${byteSize(friend.txBytes || 0)}` : '';
}

// renderFriends shows host session run's friends: allowed, blocked, and
// let in by -open. Like approvals, actions name the session.
function renderFriends(friends, run) {
  els.friendsPanel.hidden = !run || friends.length === 0;
  const shown = JSON.stringify([run, friends.map((f) => [f.id, f.status, f.name || ''])]);
  if (shown === friendsShown && !renaming) {
    for (const friend of friends) {
      const row = friendRow(friend.id);
      const who = row?.querySelector('.friend-who');
      if (!who) continue;
      let traffic = who.querySelector('.friend-traffic');
      const text = trafficText(friend);
      if (!text) {
        traffic?.remove();
        continue;
      }
      if (!traffic) {
        traffic = document.createElement('span');
        traffic.className = 'friend-traffic';
        who.append(traffic);
      }
      traffic.textContent = text;
    }
    return;
  }
  if (renaming) {
    const still = friends.some((f) => f.id === renaming.id && f.status === 'allowed');
    if (renaming.run === run && still && friendRow(renaming.id)?.querySelector('input')) {
      return;
    }
    if (renaming.run === run && !still) {
      appendLog('host', `stopped renaming ${renaming.id}: they're no longer an allowed friend`);
    }
    renaming = null;
  }
  els.friendsList.textContent = '';
  friendsShown = shown;
  for (const friend of friends) {
    const row = document.createElement('div');
    row.className = 'friend-row';
    row.dataset.friend = friend.id;
    const who = document.createElement('div');
    who.className = 'friend-who';
    const actions = document.createElement('div');
    actions.className = 'friend-actions';
    const button = (text, primary, call) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = primary ? 'primary small' : 'small';
      b.textContent = text;
      b.addEventListener('click', async () => {
        for (const other of actions.querySelectorAll('button')) other.disabled = true;
        try {
          await runAction(call, 'host');
        } finally {
          for (const other of actions.querySelectorAll('button')) other.disabled = false;
        }
      });
      return b;
    };

    const name = document.createElement('strong');
    name.textContent = friend.name || 'no name';
    const id = document.createElement('code');
    id.textContent = friend.id;
    const status = document.createElement('span');
    status.className = `friend-status ${friend.status}`;
    status.textContent = friendStatus[friend.status] || friend.status;
    who.append(name, id, status);
    if (friend.path) {
      // potato's peers report: how this PC reaches them, and what it
      // carried since the host first saw them this run.
      const traffic = document.createElement('span');
      traffic.className = 'friend-traffic';
      traffic.textContent = trafficText(friend);
      who.append(traffic);
    }
    if (friend.status === 'blocked') {
      actions.append(button('Allow', true, () => api.ApproveFriend(run, friend.id)));
    } else {
      if (friend.status === 'allowed') {
        const rename = document.createElement('button');
        rename.type = 'button';
        rename.className = 'small rename';
        rename.textContent = 'Rename';
        rename.addEventListener('click', () => startRename(row, friend, run));
        actions.append(rename);
      } else {
        // An -open guest stays only for this run unless allowed.
        actions.append(button('Allow', false, () => api.ApproveFriend(run, friend.id)));
      }
      actions.append(button('Kick', false, () => api.KickFriend(run, friend.id)));
    }
    row.append(who, actions);
    els.friendsList.append(row);
  }
}

// startRename turns friend's row into a name field with Save and Cancel.
function startRename(row, friend, run) {
  if (renaming) endRename();
  row = friendRow(friend.id) || row;
  const me = { run, id: friend.id, saving: false };
  renaming = me;
  const field = document.createElement('input');
  field.type = 'text';
  field.className = 'friend-name-input';
  field.spellcheck = false;
  field.value = friend.name || '';
  field.setAttribute('aria-label', `Name for ${friend.id}`);
  const save = document.createElement('button');
  save.type = 'button';
  save.className = 'primary small';
  save.textContent = 'Save';
  const cancel = document.createElement('button');
  cancel.type = 'button';
  cancel.className = 'small';
  cancel.textContent = 'Cancel';
  // A Save answers only this rename, not a later one of the same friend.
  const mine = () => renaming === me;
  const submit = async () => {
    if (!mine() || renaming.saving) return;
    renaming.saving = true;
    field.disabled = save.disabled = true;
    let ok = false;
    await runAction(async () => {
      await api.RenameFriend(run, friend.id, field.value);
      ok = true;
    }, 'host');
    if (!mine()) return;
    renaming.saving = false;
    field.disabled = save.disabled = false;
    if (ok) {
      endRename();
    } else {
      field.focus();
    }
  };
  field.addEventListener('keydown', (event) => {
    if (event.isComposing) return;
    if (event.key === 'Enter') submit();
    if (event.key === 'Escape' && mine()) endRename();
  });
  save.addEventListener('click', submit);
  cancel.addEventListener('click', () => {
    if (mine()) endRename();
  });
  const who = row.querySelector('.friend-who');
  const actions = row.querySelector('.friend-actions');
  who.replaceChildren(field);
  actions.replaceChildren(save, cancel);
  field.focus();
  field.select();
}

// renderRefusal shows why potato refused to start hosting, and what this
// window can do about it. An audience change shows exactly which service
// would become reachable, and by whom, before Keep access and start.
function renderRefusal(ref) {
  els.refusalPanel.hidden = !ref;
  if (!ref) return;
  els.refusalTitle.textContent = ref.title;
  els.refusalMessage.textContent = ref.message;
  els.refusalAdvice.textContent = ref.advice || '';
  els.refusalAdvice.hidden = !ref.advice;

  const audience = ref.audience;
  els.refusalAudience.hidden = !audience;
  els.audienceFriends.textContent = '';
  if (audience) {
    els.audienceShare.textContent = audience.share;
    els.audienceRecorded.textContent = audience.recorded;
    els.audienceRequested.textContent = audience.requested;
    els.audienceWho.textContent = audience.who;
    for (const id of audience.friends || []) {
      const row = document.createElement('div');
      row.className = 'friend-row';
      const label = document.createElement('code');
      label.textContent = id;
      row.append(label);
      els.audienceFriends.append(row);
    }
    els.audienceBlocked.hidden = !audience.blocked;
    els.audienceBlocked.textContent = audience.blocked === 1
      ? '1 blocked friend stays blocked.'
      : `${audience.blocked} blocked friends stay blocked.`;
  }
  els.keepAccess.hidden = !audience;
  els.separateShare.hidden = !ref.separateApp;
  els.chooseShare.hidden = !ref.choose;
  els.startAdopted.hidden = !ref.startShare;
  els.startAdopted.textContent = ref.startShare ? `Start share "${ref.startShare}"` : 'Start share';
  els.dismissRefusal.textContent = audience ? 'Cancel' : 'Dismiss';
}

// creatingShare is true while Create and start runs: a state update then
// must not enable it again.
let creatingShare = false;

// createAsked is set when Create and start hands a new share to potato,
// and createSeen once the state shows potato creating it. When it no
// longer does, the form is shown again with what was typed if the name
// turned out to be taken. It's cleared unless the run failed: then what
// was typed is there to try again.
let createAsked = false;
let createSeen = false;

function followCreate(state) {
  if (!createAsked) return;
  if (state.creating) {
    createSeen = true;
    return;
  }
  if (!createSeen) return;
  createAsked = createSeen = false;
  if (state.hostRefusal?.rename) {
    showNewShare();
    return;
  }
  if (state.host?.phase === 'error') return;
  els.newShareName.value = '';
  els.newShareTCP.value = '';
  els.newShareUDP.value = '';
  els.newShareTarget.value = '';
}

// shareAction is the row action being confirmed: { kind: 'remove' | 'move',
// name, text }. It survives re-rendering, and so does what was typed.
let shareAction = null;
let shareActionBusy = false;

// shareActionForm asks for a name before removing a share for good, or
// before moving the default identity into a new share.
function shareActionForm(share, hostActive) {
  const form = document.createElement('form');
  form.className = 'share-action';
  const remove = shareAction.kind === 'remove';
  const label = document.createElement('div');
  label.className = 'microcopy';
  label.textContent = remove
    ? `Removing "${share.name}" deletes its identity and guest list: its invites stop working for good. Type its name to confirm.`
    : 'Moving the default identity into a saved share keeps its invite and approved friends. Name the share.';
  const input = document.createElement('input');
  input.type = 'text';
  input.maxLength = 32;
  input.spellcheck = false;
  input.autocomplete = 'off';
  input.value = shareAction.text;
  input.addEventListener('input', () => {
    shareAction.text = input.value;
  });
  const go = document.createElement('button');
  go.type = 'submit';
  go.className = remove ? 'small danger' : 'primary small';
  go.textContent = remove ? 'Remove for good' : 'Move';
  go.disabled = hostActive || shareActionBusy || !!currentState.sharesBusy;
  const cancel = document.createElement('button');
  cancel.type = 'button';
  cancel.className = 'small';
  cancel.textContent = 'Cancel';
  cancel.addEventListener('click', () => {
    shareAction = null;
    render(currentState);
  });
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (shareActionBusy) return;
    shareActionBusy = true;
    go.disabled = true;
    const action = shareAction;
    try {
      if (action.kind === 'remove') {
        await api.RemoveShare(action.name, action.text);
      } else {
        await api.AdoptShare(shareName(action.text));
      }
      shareAction = null;
    } catch (err) {
      await logError('host', err);
    } finally {
      shareActionBusy = false;
      render(currentState);
    }
  });
  const buttons = document.createElement('div');
  buttons.className = 'actions';
  buttons.append(go, cancel);
  form.append(label, input, buttons);
  queueMicrotask(() => {
    if (document.activeElement === document.body) input.focus();
  });
  return form;
}

// shareName is a typed share name as potato wants it: lowercase, with -
// for the spaces between words. "Hand Test" becomes "hand-test" rather
// than a refusal; spaces at either end go, and the rest of potato's rule
// (letters, digits, - or _, starting with a letter or digit) is left for
// it to explain. It is applied on submit, so the field keeps what was
// typed, an IME's text and undo included.
function shareName(text) {
  return text.trim().toLowerCase().replace(/\s+/g, '-');
}

function shareActionButton(text, action, hostActive) {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'small';
  button.textContent = text;
  button.disabled = hostActive || shareActionBusy || !!currentState.sharesBusy;
  button.addEventListener('click', () => {
    // A second click on the open form's button keeps what was typed.
    if (!(shareAction && shareAction.kind === action.kind && shareAction.name === action.name)) {
      shareAction = { ...action, text: '' };
    }
    render(currentState);
  });
  return button;
}

// renderShares lists the saved shares, marking the one Start hosting
// starts. Another can be picked only while nothing is hosted.
// sharesShown is what the share list was built from: it is built again
// only when that changes, so the confirmation being typed keeps its
// input (an IME's too).
let sharesShown = '';

function renderShares(state, hostActive) {
  const shares = state.shares || [];
  const shown = JSON.stringify([shares, state.hostShare || '', hostActive, shareActionBusy, !!state.sharesBusy,
    shareAction ? [shareAction.kind, shareAction.name] : null]);
  if (shown !== sharesShown) {
    sharesShown = shown;
    buildShareList(state, shares, hostActive);
  }
  renderShareMessages(state, shares, hostActive);
}

function buildShareList(state, shares, hostActive) {
  // The confirmation form is built again: keep the caret where it was.
  const typing = els.shareList.querySelector('.share-action input');
  const caret = typing && document.activeElement === typing ? [typing.selectionStart, typing.selectionEnd] : null;
  els.shareList.textContent = '';
  for (const share of shares) {
    const row = document.createElement('div');
    row.className = 'friend-row share-row';
    const current = share.name === (state.hostShare || '');
    row.classList.toggle('current', current);
    const text = document.createElement('div');
    const title = document.createElement('strong');
    title.textContent = share.label;
    const detail = document.createElement('div');
    detail.className = 'microcopy';
    detail.textContent = [share.service, share.status, share.friends].filter(Boolean).join(' · ');
    text.append(title, detail);
    if (share.problem) {
      const problem = document.createElement('div');
      problem.className = 'microcopy warning-text';
      problem.textContent = share.problem;
      text.append(problem);
    }
    const pick = document.createElement('button');
    pick.type = 'button';
    pick.className = 'small';
    pick.textContent = current ? 'Selected' : 'Use';
    pick.disabled = current || hostActive;
    pick.addEventListener('click', () => runAction(() => api.SelectShare(share.name), 'host'));
    const buttons = document.createElement('div');
    buttons.className = 'friend-actions';
    buttons.append(pick);
    // A saved share can be removed; the default identity, until it has
    // moved, can be moved into a saved share.
    let action = null;
    if (share.name) {
      action = { kind: 'remove', name: share.name };
      buttons.append(shareActionButton('Remove…', action, hostActive));
    } else if (share.canMove) {
      action = { kind: 'move', name: '' };
      buttons.append(shareActionButton('Move into a share…', action, hostActive));
    }
    row.append(text, buttons);
    els.shareList.append(row);
    if (action && shareAction && shareAction.kind === action.kind && shareAction.name === action.name) {
      els.shareList.append(shareActionForm(share, hostActive));
    }
  }
  const input = els.shareList.querySelector('.share-action input');
  if (input && caret) {
    input.focus();
    input.setSelectionRange(caret[0], caret[1]);
  }
}

function renderShareMessages(state, shares, hostActive) {
  els.sharesError.hidden = !state.sharesError;
  els.sharesError.textContent = state.sharesError || '';
  els.sharesNote.hidden = !state.sharesNote;
  els.sharesNote.textContent = state.sharesNote || '';
  els.sharesMessage.hidden = !state.sharesMessage;
  els.sharesMessage.textContent = state.sharesMessage || '';
  els.resumeAdoption.hidden = !state.adoptionPending;
  els.resumeAdoption.disabled = hostActive || !!state.sharesBusy;
  els.newShareToggle.disabled = hostActive;
  els.createShare.disabled = hostActive || creatingShare || !!state.sharesBusy;
  els.sharesLoading.hidden = shares.length > 0 || !!state.sharesError;

  // The app list is the catalog; fill it once, keeping the choice.
  if (els.newShareApp.options.length === 0) {
    for (const app of state.apps || []) {
      const option = document.createElement('option');
      option.value = app.id;
      option.textContent = `${app.name} (${app.ports})${app.status === 'candidate' ? ' · candidate' : ''}`;
      els.newShareApp.append(option);
    }
    // Ports that aren't a catalog app's: the window asks for them.
    const custom = document.createElement('option');
    custom.value = 'custom';
    custom.textContent = 'Custom ports…';
    els.newShareApp.append(custom);
    showCustomPorts();
  }

  // While a connection test runs, show its ephemeral ports rather than the
  // saved share's; while a new share is being created, the selected one isn't
  // what runs.
  if (hostActive && state.host?.selfTest) {
    els.hostTCP.textContent = state.host.tcp || '—';
    els.hostUDP.textContent = state.host.udp || '—';
    els.hostTarget.textContent = state.host.target || '—';
    return;
  }
  const current = state.creating ? null : shares.find((share) => share.name === (state.hostShare || ''));
  els.hostTCP.textContent = current?.tcp || '—';
  els.hostUDP.textContent = current?.udp || '—';
  els.hostTarget.textContent = current?.target || '—';
}

function showNewShare(appID, choosing) {
  els.newShareForm.hidden = false;
  els.newShareNote.hidden = !choosing;
  if (appID) els.newShareApp.value = appID;
  showCustomPorts();
  els.newShareName.focus();
}

// showCustomPorts asks for ports when the new share serves custom ones.
function showCustomPorts() {
  els.customPorts.hidden = els.newShareApp.value !== 'custom';
}

function render(state) {
  currentState = state;
  document.body.dataset.theme = state.theme || 'ditherfield';
  els.themeSelect.value = state.theme || 'ditherfield';

  renderTunnel('host', state.host || { phase: 'idle' });
  renderTunnel('join', state.join || { phase: 'idle' });
  renderQuality(state.join || {});

  const hostActive = activePhase(state.host?.phase);
  const testingHost = hostActive && !!state.host?.selfTest;
  els.startHost.disabled = hostActive || !!state.sharesBusy;
  els.startTestHost.disabled = hostActive || !!state.sharesBusy;
  els.stopHost.disabled = !hostActive;
  els.hostTestBadge.hidden = !testingHost;
  els.hostTitle.textContent = testingHost ? 'Connection test' : 'Host a server';
  els.hostCopy.textContent = testingHost
    ? 'A temporary test page and UDP echo. Friends you approve can check the connection while it stays open; nothing is saved.'
    : 'Share a game or app server through a private tailcat tunnel. Each share has its own invite and guest list, and its invite stays the same across restarts.';
  els.sharesPanel.hidden = testingHost;
  els.friendsPanelLabel.textContent = testingHost ? 'Connected testers' : 'Friends of this share';
  els.friendsPanelNote.textContent = testingHost
    ? 'Path and traffic update every 30 seconds. Approvals end when you stop the test.'
    : 'Kick disconnects a friend and blocks them; Allow lets them back in. Names are yours: potato keeps them with the approval.';
  const invitePlaceholder = state.host?.phase === 'starting'
    ? (testingHost ? 'Starting connection test…' : 'Starting host…')
    : 'Start hosting to generate an invite.';
  setSecret(els.hostInvite, state.host?.invite || '', invitePlaceholder);
  els.copyInvite.disabled = !state.host?.invite;
  els.sendHostCommand.disabled = !hostActive;
  renderPendingFriends(state.pendingFriends || [], state.host?.run || 0);
  renderFriends(state.friends || [], state.host?.phase === 'ready' ? state.host.run : 0);
  const unset = state.defaultUnset && !state.hostShare;
  els.hostShare.hidden = testingHost || (!state.creating && !state.hostShare && !unset);
  els.hostShare.textContent = testingHost
    ? ''
    : state.creating
      ? `Creating share "${state.creating}".`
      : state.hostShare
        ? `Start hosting starts saved share "${state.hostShare}".`
        : unset ? 'Nothing is chosen to share yet: Start hosting asks what to share.' : '';
  renderRefusal(state.hostRefusal);
  renderShares(state, hostActive);
  followCreate(state);

  // Only replace the box when the backend's invite changed (a clicked link,
  // say). Unrelated state updates must not wipe an invite being typed.
  // A link clicked again replaces the box even with the same text.
  if ((state.invite || '') !== lastStateInvite || (state.inviteSeq || 0) !== lastInviteSeq) {
    lastStateInvite = state.invite || '';
    lastInviteSeq = state.inviteSeq || 0;
    els.inviteInput.value = lastStateInvite;
    if (lastStateInvite && state.inviteFromLink) {
      inviteArrivedAt = performance.now();
      setTimeout(updateJoinControls, joinSettleMs + 50);
    }
  }
  const joinActive = activePhase(state.join?.phase);
  els.stopJoin.disabled = !joinActive;
  renderJoinRefusal();
  requestPreview();
  els.accessLabel.textContent = state.join?.accessLabel || 'Address';
  setSecret(els.accessAddress, state.join?.access || '', 'Not connected.');
  els.accessHelp.textContent = state.join?.accessHelp || '';
  els.accessHelp.hidden = !state.join?.accessHelp;
  els.copyAccess.disabled = !state.join?.access;
  renderLaunch(state);
  renderSelfTest(state);
  renderLauncherCleanup(state);

  const warnings = [state.settingsWarning, state.registrationWarning].filter(Boolean);
  els.warningBar.hidden = warnings.length === 0;
  els.warningBar.textContent = warnings.join(' · ');

  if (!state.protocolSupported) {
    els.protocolStatus.textContent = 'URI registration is unsupported on this platform.';
    els.registerProtocol.disabled = true;
    els.unregisterProtocol.disabled = true;
  } else {
    if (state.protocolRegistered) {
      els.protocolStatus.textContent = 'potato:// links open this window. Confirmation is still required.';
    } else if (state.protocolHolder) {
      // Say who would be replaced before Enable is pressed.
      els.protocolStatus.textContent = `potato:// links currently open ${state.protocolHolder}.`;
    } else {
      els.protocolStatus.textContent = 'potato:// links do not open this window.';
    }
    els.registerProtocol.textContent = state.protocolHolder ? 'Switch to this window' : 'Enable';
    els.registerProtocol.disabled = !!state.protocolRegistered;
    els.unregisterProtocol.disabled = !state.protocolRegistered;
  }

  if (state.inviteFromLink && state.invite && (state.inviteSeq || 0) !== lastAutoInvite) {
    lastAutoInvite = state.inviteSeq || 0;
    setScreen('join');
  }

  paintBackdrop(document.body.dataset.theme);
}

els.themeSelect.addEventListener('change', async () => {
  await runAction(() => api.SetTheme(els.themeSelect.value), 'theme');
  // If saving failed, show the theme still in use, not the one picked.
  els.themeSelect.value = currentState?.theme || 'ditherfield';
});

els.startHost.addEventListener('click', () => {
  // Nothing chosen yet: potato serves any app, so ask what to share.
  if (currentState?.defaultUnset && !currentState?.hostShare) {
    showNewShare('', true);
    return;
  }
  runAction(() => api.StartHost(), 'host');
});
els.startTestHost.addEventListener('click', () => {
  runAction(() => api.StartTestHost(), 'host');
});
els.chooseShare.addEventListener('click', () => showNewShare('', true));
els.stopHost.addEventListener('click', () => {
  // Stop names the session it showed: one started since isn't stopped.
  runAction(() => api.StopHost(currentState?.host?.run || 0), 'host');
});
// The panel's starts hide it once the start begins; until then, a second
// click would only be refused as "already running".
async function startFromRefusal(button, call) {
  button.disabled = true;
  try {
    await runAction(call, 'host');
  } finally {
    button.disabled = false;
  }
}
els.keepAccess.addEventListener('click', () => startFromRefusal(els.keepAccess, () => api.KeepAccessAndStart()));
els.startAdopted.addEventListener('click', () => startFromRefusal(els.startAdopted, () => api.StartAdoptedShare()));
els.separateShare.addEventListener('click', () => {
  showNewShare(currentState?.hostRefusal?.separateApp);
});
els.refreshShares.addEventListener('click', () => {
  runAction(() => api.RefreshShares(), 'host');
});
els.newShareToggle.addEventListener('click', () => showNewShare());
els.newShareApp.addEventListener('change', showCustomPorts);
els.resumeAdoption.addEventListener('click', async () => {
  els.resumeAdoption.disabled = true;
  try {
    await runAction(() => api.ResumeAdoption(), 'host');
  } finally {
    els.resumeAdoption.disabled = activePhase(currentState?.host?.phase) || !!currentState?.sharesBusy;
  }
});
els.cancelNewShare.addEventListener('click', () => {
  els.newShareForm.hidden = true;
});
els.newShareForm.addEventListener('submit', async (event) => {
  event.preventDefault();
  if (creatingShare) return;
  creatingShare = true;
  els.createShare.disabled = true;
  // Set before the call: potato may already answer while it returns.
  // The form hides now, so an answer that shows it again stays shown.
  createAsked = true;
  createSeen = false;
  els.newShareForm.hidden = true;
  try {
    if (els.newShareApp.value === 'custom') {
      await api.CreateCustomShare(shareName(els.newShareName.value), els.newShareTCP.value, els.newShareUDP.value, els.newShareTarget.value);
    } else {
      await api.CreateShare(shareName(els.newShareName.value), els.newShareApp.value);
    }
    // What was typed stays until potato has the share (followCreate).
  } catch (err) {
    createAsked = createSeen = false;
    els.newShareForm.hidden = false;
    await logError('host', err);
  } finally {
    creatingShare = false;
    els.createShare.disabled = activePhase(currentState?.host?.phase) || !!currentState?.sharesBusy;
  }
});
els.dismissRefusal.addEventListener('click', () => {
  runAction(() => api.DismissRefusal(), 'host');
});
els.startJoin.addEventListener('click', () => {
  if (joinSettling()) return;
  runAction(() => api.StartJoin(els.inviteInput.value), 'join');
});
els.stopJoin.addEventListener('click', () => {
  runAction(() => api.StopJoin(currentState?.join?.run || 0), 'join');
});
els.inviteInput.addEventListener('input', (event) => {
  requestPreview(event.inputType === 'insertFromPaste');
  renderJoinRefusal();
});
els.retryJoin.addEventListener('click', async () => {
  els.retryJoin.disabled = true;
  try {
    await runAction(() => api.RetryJoin(), 'join');
  } finally {
    els.retryJoin.disabled = activePhase(currentState?.join?.phase);
  }
});
// Both name the join session they were shown for.
els.launchGame.addEventListener('click', () => {
  runAction(() => api.LaunchGame(currentState?.join?.run || 0), 'join');
});
els.removeLauncherServers.addEventListener('click', async () => {
  els.removeLauncherServers.disabled = true;
  await runAction(() => api.RemoveLauncherServers(), 'join');
  // A call refused at once changes no state: show the button as it is.
  if (currentState) renderLauncherCleanup(currentState);
});
els.chooseProgram.addEventListener('click', () => {
  runAction(() => api.ChooseProgram(currentState?.join?.run || 0), 'join');
});
els.runSelfTest.addEventListener('click', () => {
  runAction(() => api.RunSelfTest(currentState?.join?.run || 0), 'join');
});
els.dismissJoinRefusal.addEventListener('click', () => {
  runAction(() => api.DismissJoinRefusal(), 'join');
});

const copyTimers = new WeakMap();

async function copyWithFeedback(text, method, feedbackEl, label) {
  const ok = await method(text);
  feedbackEl.textContent = ok ? `${label} copied` : 'copy failed';
  const prev = copyTimers.get(feedbackEl);
  if (prev) window.clearTimeout(prev);
  copyTimers.set(
    feedbackEl,
    window.setTimeout(() => {
      feedbackEl.textContent = '';
      copyTimers.delete(feedbackEl);
    }, 1800),
  );
}

els.copyInvite.addEventListener('click', () => {
  runAction(() => copyWithFeedback(currentState?.host?.invite || '', api.CopyText, els.copyInviteStatus, 'invite'), 'clipboard');
});
els.copyAccess.addEventListener('click', () => {
  runAction(() => copyWithFeedback(currentState?.join?.access || '', api.CopyText, els.copyAccessStatus, 'address'), 'clipboard');
});

const commandHistory = [];
let commandHistoryIdx = 0;
let commandDraft = ''; // what was being typed before Up

els.sendHostCommand.addEventListener('click', () => {
  const command = els.hostCommand.value;
  if (command.trim() && commandHistory[commandHistory.length - 1] !== command) {
    commandHistory.push(command);
    if (commandHistory.length > 25) commandHistory.shift();
  }
  commandHistoryIdx = commandHistory.length;
  commandDraft = '';
  els.hostCommand.value = '';
  runAction(() => api.SendHostCommand(currentState?.host?.run || 0, command), 'host');
});
els.hostCommand.addEventListener('keydown', (event) => {
  if (event.isComposing) return;
  if (event.key === 'Enter' && !els.sendHostCommand.disabled) {
    els.sendHostCommand.click();
    return;
  }
  if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return;
  const step = event.key === 'ArrowUp' ? -1 : 1;
  const to = Math.max(0, Math.min(commandHistory.length, commandHistoryIdx + step));
  if (to === commandHistoryIdx) return;
  event.preventDefault();
  if (commandHistoryIdx === commandHistory.length) commandDraft = els.hostCommand.value;
  commandHistoryIdx = to;
  els.hostCommand.value = to === commandHistory.length ? commandDraft : commandHistory[to];
});

els.registerProtocol.addEventListener('click', () => {
  runAction(() => api.RegisterProtocol(), 'registry');
});
els.unregisterProtocol.addEventListener('click', () => {
  runAction(() => api.UnregisterProtocol(), 'registry');
});

function hexColor(hex) {
  return [
    parseInt(hex.slice(0, 2), 16),
    parseInt(hex.slice(2, 4), 16),
    parseInt(hex.slice(4, 6), 16),
  ];
}

function mix(a, b, t) {
  return a + (b - a) * t;
}

function sampleStops(stops, t) {
  t = Math.max(0, Math.min(1, t));
  for (let i = 0; i < stops.length - 1; i++) {
    const a = stops[i];
    const b = stops[i + 1];
    if (t >= a.at && t <= b.at) {
      const u = (t - a.at) / (b.at - a.at);
      return [mix(a.c[0], b.c[0], u), mix(a.c[1], b.c[1], u), mix(a.c[2], b.c[2], u)];
    }
  }
  return stops[stops.length - 1].c;
}

function hashPixel(x, y, seed) {
  let n = x * 374761393 + y * 668265263 + seed * 1442695041;
  n = (n ^ (n >>> 13)) * 1274126177;
  return ((n ^ (n >>> 16)) >>> 0) / 4294967295;
}

function ridgeNoise(x) {
  return Math.sin(x * 0.071) * 0.52 + Math.sin(x * 0.173 + 1.9) * 0.28 + Math.sin(x * 0.331 + 4.1) * 0.2;
}

function ridgeHeight(x, layer) {
  const bases = [0.60, 0.69, 0.78, 0.86];
  const amps = [0.075, 0.056, 0.041, 0.029];
  const freqs = [1.0, 1.7, 2.5, 3.5];
  return bases[layer] + ridgeNoise(x * freqs[layer] + layer * 31) * amps[layer];
}

const littleEndian = (() => {
  const b = new ArrayBuffer(4);
  new DataView(b).setUint32(0, 0x0a0b0c0d, true);
  return new Uint8Array(b)[0] === 0x0d;
})();

function packRGBA(r, g, b, a = 255) {
  return littleEndian
    ? (((a & 255) << 24) | ((b & 255) << 16) | ((g & 255) << 8) | (r & 255)) >>> 0
    : (((r & 255) << 24) | ((g & 255) << 16) | ((b & 255) << 8) | (a & 255)) >>> 0;
}

const bayer8 = new Uint8Array([
  0, 32, 8, 40, 2, 34, 10, 42,
  48, 16, 56, 24, 50, 18, 58, 26,
  12, 44, 4, 36, 14, 46, 6, 38,
  60, 28, 52, 20, 62, 30, 54, 22,
  3, 35, 11, 43, 1, 33, 9, 41,
  51, 19, 59, 27, 49, 17, 57, 25,
  15, 47, 7, 39, 13, 45, 5, 37,
  63, 31, 55, 23, 61, 29, 53, 21,
]);

function buildStopLUT(stops) {
  const lut = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    const [r, g, b] = sampleStops(stops, i / 255);
    lut[i] = packRGBA(Math.round(r), Math.round(g), Math.round(b));
  }
  return lut;
}

const ditherLUT = buildStopLUT([
  { at: 0.00, c: hexColor('07070d') },
  { at: 0.24, c: hexColor('25102d') },
  { at: 0.48, c: hexColor('84255f') },
  { at: 0.72, c: hexColor('f04f83') },
  { at: 1.00, c: hexColor('ffc07a') },
]);

const emberLUT = buildStopLUT([
  { at: 0.00, c: hexColor('090504') },
  { at: 0.28, c: hexColor('281108') },
  { at: 0.58, c: hexColor('7a2b10') },
  { at: 0.84, c: hexColor('e86e25') },
  { at: 1.00, c: hexColor('ffd08a') },
]);

const darkLUT = buildStopLUT([
  { at: 0.00, c: hexColor('04080f') },
  { at: 0.28, c: hexColor('0b1a2b') },
  { at: 0.58, c: hexColor('144052') },
  { at: 0.84, c: hexColor('39b8a5') },
  { at: 1.00, c: hexColor('9bf7ff') },
]);

function ridgeColumnsFrom(w, layers, baseStart, baseStep, ampStart, ampScale) {
  const cols = [];
  for (let l = 0; l < layers; l++) {
    const col = new Float32Array(w);
    const base = baseStart + l * baseStep;
    const amp = ampStart * Math.pow(ampScale, l);
    const freq = 1.0 + l * 0.82;
    const shift = l * 31;
    for (let x = 0; x < w; x++) {
      col[x] = base + ridgeNoise((x / w) * freq + shift) * amp;
    }
    cols.push(col);
  }
  return cols;
}

function renderDitherfieldImage(ctx, w, h) {
  const image = ctx.createImageData(w, h);
  const pixels = new Uint32Array(image.data.buffer);
  const ridges = [];
  for (let l = 0; l < 4; l++) {
    const col = new Float32Array(w);
    for (let x = 0; x < w; x++) col[x] = ridgeHeight(x / w, l);
    ridges.push(col);
  }
  const sunX = w * 0.53;
  const sunY = h * 0.34;
  const sunR = Math.max(7, w * 0.095);
  const steps = 7;

  for (let y = 0; y < h; y++) {
    const ny = y / h;
    const dy = (y - sunY) / h;
    const sky = Math.max(0, 1 - ny * 1.25) * 0.24;
    const rowOff = y * w;
    const bayerRow = (y & 7) << 3;
    const sunBand = y % 7 === 0 && y > sunY - sunR * 0.1;

    for (let x = 0; x < w; x++) {
      const dx = (x - sunX) / w;
      const dist = Math.sqrt(dx * dx * 1.35 + dy * dy * 2.25);
      const glow = Math.max(0, 1 - dist * 2.2);
      let shade = 0.06 + sky + glow * 0.66;

      if (!sunBand) {
        const sunDist = Math.hypot(x - sunX, y - sunY);
        if (sunDist < sunR) {
          shade = Math.max(shade, 0.78 + (1 - sunDist / sunR) * 0.2);
        }
      }

      for (let layer = 0; layer < 4; layer++) {
        if (ny > ridges[layer][x]) {
          shade = 0.025 + layer * 0.025;
          break;
        }
      }

      const threshold = (bayer8[bayerRow + (x & 7)] + 0.5) / 64;
      const q = Math.max(0, Math.min(255, Math.round((Math.floor(shade * steps + threshold) / steps) * 255)));
      pixels[rowOff + x] = ditherLUT[q];
    }
  }
  return image;
}

function renderEmberImage(ctx, w, h) {
  const image = ctx.createImageData(w, h);
  const pixels = new Uint32Array(image.data.buffer);
  const ridges = ridgeColumnsFrom(w, 3, 0.64, 0.10, 0.065, 0.75);
  const steps = 8;

  for (let y = 0; y < h; y++) {
    const ny = y / h;
    const horizon = Math.max(0, 1 - Math.abs(ny - 0.54) * 2.15) * 0.52;
    const rowOff = y * w;
    const bayerRow = (y & 7) << 3;

    for (let x = 0; x < w; x++) {
      const nx = x / w;
      const vignette = 1 - Math.abs(nx - 0.5) * 0.42;
      let shade = 0.05 + horizon * vignette + Math.max(0, 1 - ny * 1.5) * 0.12;
      if (ny < 0.72 && hashPixel(x, y, 19) > 0.986) {
        shade = Math.min(1, shade + 0.34);
      }
      for (let layer = 0; layer < 3; layer++) {
        if (ny > ridges[layer][x]) {
          shade = 0.03 + layer * 0.028;
          break;
        }
      }
      const threshold = (bayer8[bayerRow + (x & 7)] + 0.5) / 64;
      const q = Math.max(0, Math.min(255, Math.round((Math.floor(shade * steps + threshold) / steps) * 255)));
      pixels[rowOff + x] = emberLUT[q];
    }
  }
  return image;
}

function renderAuroraImage(ctx, w, h) {
  const image = ctx.createImageData(w, h);
  const pixels = new Uint32Array(image.data.buffer);
  const ridges = ridgeColumnsFrom(w, 3, 0.66, 0.095, 0.062, 0.74);
  const steps = 8;

  for (let y = 0; y < h; y++) {
    const ny = y / h;
    const rowOff = y * w;
    const bayerRow = (y & 7) << 3;

    for (let x = 0; x < w; x++) {
      const nx = x / w;
      const wave = 0.28 + Math.sin(nx * 6.2 + 0.7) * 0.07 + Math.sin(nx * 13.0) * 0.03;
      const band = Math.max(0, 1 - Math.abs(ny - wave) * 4.5);
      const shimmer = 0.7 + 0.3 * Math.sin(nx * 24 + ny * 9);
      let shade = 0.05 + band * shimmer * 0.66 + Math.max(0, 1 - ny * 1.4) * 0.14;

      if (ny < 0.65 && hashPixel(x, y, 47) > 0.992) {
        shade = Math.min(1, shade + 0.32);
      }
      for (let layer = 0; layer < 3; layer++) {
        if (ny > ridges[layer][x]) {
          shade = 0.03 + layer * 0.025;
          break;
        }
      }
      const threshold = (bayer8[bayerRow + (x & 7)] + 0.5) / 64;
      const q = Math.max(0, Math.min(255, Math.round((Math.floor(shade * steps + threshold) / steps) * 255)));
      pixels[rowOff + x] = darkLUT[q];
    }
  }
  return image;
}

const backdropCache = new Map();

function sizeBackdrop() {
  const ratio = window.innerHeight / Math.max(1, window.innerWidth);
  els.backdrop.width = 192;
  els.backdrop.height = Math.max(108, Math.min(180, Math.round(192 * ratio)));
  backdropCache.clear();
  paintedTheme = '';
}

function paintBackdrop(theme) {
  if (theme === paintedTheme) return;
  paintedTheme = theme;
  const canvas = els.backdrop;
  const ctx = canvas.getContext('2d', { alpha: false });
  const w = canvas.width;
  const h = canvas.height;
  if (theme === 'retro95') {
    ctx.fillStyle = '#008080';
    ctx.fillRect(0, 0, w, h);
    return;
  }
  const key = `${theme}:${w}x${h}`;
  let image = backdropCache.get(key);
  if (!image) {
    if (theme === 'ditherfield') {
      image = renderDitherfieldImage(ctx, w, h);
    } else if (theme === 'ember') {
      image = renderEmberImage(ctx, w, h);
    } else {
      image = renderAuroraImage(ctx, w, h);
    }
    backdropCache.set(key, image);
  }
  ctx.putImageData(image, 0, 0);
}

let resizeTimer = 0;
window.addEventListener('resize', () => {
  window.clearTimeout(resizeTimer);
  resizeTimer = window.setTimeout(() => {
    sizeBackdrop();
    paintBackdrop(document.body.dataset.theme || 'ditherfield');
  }, 80);
});

runtime.Events.On('potato:state', (event) => {
  if (newer(event.data)) render(event.data);
});

els.saveReport.addEventListener('click', async () => {
  els.saveReport.disabled = true;
  await runAction(() => api.SaveFieldReport(), 'ui');
  els.saveReport.disabled = false;
});

runtime.Events.On('potato:log', (event) => {
  appendLog(event.data.scope || 'potato', event.data.message || '', event.data.run || 0);
});

sizeBackdrop();
paintBackdrop('ditherfield');
appendLog('ui', 'waiting for backend state');
try {
  const state = await api.State();
  if (newer(state)) render(state);
  appendLog('ui', 'backend state loaded');
} catch (err) {
  appendLog('ui', `backend state failed: ${errorText(err)}`);
}
// The share list comes from potato itself; it arrives as a state update.
runAction(() => api.RefreshShares(), 'host');
// So does whether the SPT launcher holds potato's servers.
runAction(() => api.CheckLauncher(), 'join');
