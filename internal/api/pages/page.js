// Overfin's own pages: signing in, an invitation, a forgotten password.
// Each form posts JSON to Overfin and follows its answer. Forms that
// anyone can send first solve the server's check against scripts (a
// SHA-256 starting with enough zero bits). Links from emails keep their
// token in the fragment, which never reaches a server's logs, and are used
// only on a click, so mail scanners opening a link use nothing.
'use strict';

const page = document.body.dataset;
const $ = (id) => document.getElementById(id);
// on listens on an element the page may not have.
const on = (id, type, listener) => { const el = $(id); if (el) el.addEventListener(type, listener); };

// Opened from another site, the login cookie (SameSite=Strict) didn't
// come: the same page again, from here, brings it, with the fragment (a
// screen's code) kept.
if (page.mode === 'again') location.replace($('again').getAttribute('href') + location.hash);

async function post(path, data) {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ...data, return: page.return }),
  });
  let answer = {};
  try {
    answer = await res.json();
  } catch {
    // No JSON: the generic message below.
  }
  if (!res.ok) {
    const err = new Error(answer.detail || page.failed);
    err.status = res.status;
    throw err;
  }
  return answer;
}

// ---- The check against scripts ---------------------------------------------------

// SHA-256 (FIPS 180-4), of which the check needs only the first 32-bit
// word. Plain JavaScript: crypto.subtle needs HTTPS, and a page on a LAN
// may be plain http.
const K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);
const W = new Uint32Array(64);

// hasher gives the first word of SHA-256(prefix + n) for a number n: the
// prefix's bytes are laid out once and each try writes only its digits, with
// nothing allocated (2 to 4 times faster than a new buffer each time).
function hasher(prefix) {
  const head = new TextEncoder().encode(prefix);
  const msg = new Uint8Array(Math.ceil((head.length + 16 + 9) / 64) * 64);
  msg.set(head);
  return (n) => {
    let len = head.length;
    const digits = String(n);
    for (let i = 0; i < digits.length; i++) msg[len++] = digits.charCodeAt(i);
    const blocks = Math.ceil((len + 9) / 64);
    msg.fill(0, len, blocks * 64);
    msg[len] = 0x80;
    const bits = len * 8, end = blocks * 64;
    msg[end - 4] = bits >>> 24; msg[end - 3] = (bits >>> 16) & 255; msg[end - 2] = (bits >>> 8) & 255; msg[end - 1] = bits & 255;
    return compress(msg, blocks);
  };
}

function compress(msg, blocks) {
  let h0 = 0x6a09e667, h1 = 0xbb67ae85, h2 = 0x3c6ef372, h3 = 0xa54ff53a;
  let h4 = 0x510e527f, h5 = 0x9b05688c, h6 = 0x1f83d9ab, h7 = 0x5be0cd19;
  for (let off = 0; off < blocks * 64; off += 64) {
    for (let i = 0; i < 16; i++) {
      const j = off + i * 4;
      W[i] = (msg[j] << 24) | (msg[j + 1] << 16) | (msg[j + 2] << 8) | msg[j + 3];
    }
    for (let i = 16; i < 64; i++) {
      const x = W[i - 15], y = W[i - 2];
      const s0 = ((x >>> 7) | (x << 25)) ^ ((x >>> 18) | (x << 14)) ^ (x >>> 3);
      const s1 = ((y >>> 17) | (y << 15)) ^ ((y >>> 19) | (y << 13)) ^ (y >>> 10);
      W[i] = (W[i - 16] + s0 + W[i - 7] + s1) | 0;
    }
    let a = h0, b = h1, c = h2, d = h3, e = h4, f = h5, g = h6, h = h7;
    for (let i = 0; i < 64; i++) {
      const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
      const t1 = (h + S1 + ((e & f) ^ (~e & g)) + K[i] + W[i]) | 0;
      const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
      const t2 = (S0 + ((a & b) ^ (a & c) ^ (b & c))) | 0;
      h = g; g = f; f = e; e = (d + t1) | 0; d = c; c = b; b = a; a = (t1 + t2) | 0;
    }
    h0 = (h0 + a) | 0; h1 = (h1 + b) | 0; h2 = (h2 + c) | 0; h3 = (h3 + d) | 0;
    h4 = (h4 + e) | 0; h5 = (h5 + f) | 0; h6 = (h6 + g) | 0; h7 = (h7 + h) | 0;
  }
  return h0 >>> 0;
}

// solve gets a check from the server and finds its answer, a little at a
// time, so the page stays responsive.
async function solve() {
  const res = await fetch('/api/v1/pages/challenge');
  if (!res.ok) throw new Error(page.failed);
  const { challenge, bits } = await res.json();
  const limit = 2 ** (32 - bits);
  const firstWord = hasher(challenge + ':');
  for (let n = 0; ; ) {
    const stop = n + 5000;
    for (; n < stop; n++) {
      if (firstWord(n) < limit) return { challenge, answer: String(n) };
    }
    await new Promise((r) => setTimeout(r, 0));
  }
}

// ---- Forms ---------------------------------------------------------------------------

// run sends one form at a time, showing what went wrong.
function run(form, action) {
  if (!form) return;
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const buttons = form.querySelectorAll('button');
    for (const b of buttons) b.disabled = true;
    $('error').textContent = '';
    try {
      const answer = await action();
      if (answer && answer.next) go(answer.next);
    } catch (err) {
      $('error').textContent = err.message;
    } finally {
      for (const b of buttons) b.disabled = false;
    }
  });
}

// go leaves for next; back on /link, with the code the address brought
// (in its fragment, kept through signing in).
function go(next) {
  location.assign(next.includes('link') ? next + location.hash : next);
}

// checked sends a form anyone can send, with its check solved.
async function checked(path, data) {
  const status = $('error');
  status.textContent = page.checking;
  const proof = await solve();
  status.textContent = '';
  return post(path, { ...data, ...proof });
}

function same(a, b) {
  if ($(a).value !== $(b).value) throw new Error(page.differ);
  return $(a).value;
}

function done(text) {
  for (const form of document.forms) form.hidden = true;
  $('done').textContent = text;
  $('done').hidden = false;
  takeFocus($('done'));
}

// takeFocus gives the focus to what replaced the control that had it (now
// hidden), so it's read out and the keyboard goes on from there.
function takeFocus(el) {
  el.tabIndex = -1;
  el.focus();
}

// Signing in; a person still to confirm their address can get the email
// again.
let email = '';
run($('signin'), async () => {
  email = $('email').value.trim();
  const answer = await checked('/api/v1/signin', { email, password: $('password').value });
  if (answer.unconfirmed) {
    $('unconfirmed').hidden = false;
    return null;
  }
  return answer;
});
on('resend', 'click', async () => {
  try {
    await checked('/api/v1/signin/resend', { email });
    $('unconfirmed').textContent = page.resent;
  } catch (err) {
    $('error').textContent = err.message;
  }
});

run($('fresh'), () => post('/api/v1/signin', { password: $('password').value, fresh: true }));
run($('change'), () => post('/api/v1/signin/password', { password: same('password', 'password2') }));
// Not choosing one: that login ends, and signing in starts again.
on('leave', 'click', async (event) => {
  event.preventDefault();
  try {
    await post('/api/v1/logout', {});
  } finally {
    location.href = '/signin';
  }
});

run($('register'), async () => {
  const to = $('email').value.trim();
  await checked('/api/v1/register', { email: to });
  // What to do next is the page's title now, not the invitation.
  document.querySelector('h1').textContent = page.checkMail;
  document.title = document.title.replace(/^[^·]*/, page.checkMail + ' ');
  done(page.registered.replace('{email}', to));
  return null;
});

run($('reset'), async () => {
  const to = $('email').value.trim();
  await checked('/api/v1/reset', { email: to });
  done(page.resetSent.replace('{email}', to));
  return null;
});

// Links from emails: confirming an address, choosing a new password.
const hash = new URLSearchParams(location.hash.slice(1));
const verify = hash.get('verify');
const reset = hash.get('reset');
if (verify || reset) history.replaceState(null, '', location.pathname + location.search);
// The confirming page: its link's token, used on a click; without one, or
// when it no longer works, the way to sign in.
if (page.mode === 'confirm') {
  const failed = () => {
    $('verify').hidden = true;
    $('verify-failed').hidden = false;
    $('verify-signin').hidden = false;
    takeFocus($('verify-failed'));
  };
  if (!verify) {
    $('verify').hidden = true;
    $('verify-none').hidden = false;
    $('verify-signin').hidden = false;
  } else {
    // The address it's for (looking uses nothing up), and, for someone
    // who registered, the password they choose now.
    let choose = false;
    post('/api/v1/signin/look', { link: verify }).then((got) => {
      $('verify-email').textContent = got.email;
      choose = got.choosePassword;
      $('verify-password').hidden = !choose;
      $('verify-click').hidden = choose;
      $('verify').hidden = false;
      (choose ? $('new-password') : $('verify').querySelector('button')).focus();
    }, failed);
    $('verify').addEventListener('submit', async (event) => {
      event.preventDefault();
      $('error').textContent = '';
      const button = $('verify').querySelector('button');
      let password;
      try {
        password = choose ? same('new-password', 'new-password2') : undefined;
      } catch (err) {
        $('error').textContent = err.message;
        return;
      }
      button.disabled = true;
      try {
        const answer = await post('/api/v1/signin/verify', { link: verify, password });
        if (answer && answer.next) go(answer.next);
      } catch (err) {
        // A password the rules refuse can be fixed here; a link that no
        // longer works can't.
        if (choose && err && err.status === 400) $('error').textContent = err.message;
        else failed();
      } finally {
        button.disabled = false;
      }
    });
  }
}
if (reset && $('reset-new')) {
  $('reset').hidden = true;
  $('reset-new').hidden = false;
  // The page asks for the new password now: its title says so.
  const title = $('reset-title');
  document.title = document.title.replace(title.textContent, title.dataset.new);
  title.textContent = title.dataset.new;
  $('new-password').focus();
  run($('reset-new'), () => post('/api/v1/reset/password', { link: reset, password: same('new-password', 'new-password2') }));
}

// A setup link, for an account an admin made: the address it's for
// (looking uses nothing up), then its first password. Held until the
// address is confirmed, the page says an email is on its way.
const setup = hash.get('setup');
// Opened again without its link (a reload: the link leaves the address at
// once), or a used one: a way on, not an empty page.
if (!setup && $('setup')) {
  $('setup-none').hidden = false;
  $('setup-signin').hidden = false;
}
if (setup && $('setup')) {
  history.replaceState(null, '', location.pathname + location.search);
  post('/api/v1/setup/look', { link: setup }).then((got) => {
    $('setup-email').textContent = got.email;
    $('setup').hidden = false;
    $('new-password').focus();
  }, (err) => {
    $('error').textContent = err.message;
    $('setup-signin').hidden = false;
  });
  run($('setup'), async () => {
    const answer = await post('/api/v1/setup/password', { link: setup, password: same('new-password', 'new-password2') });
    if (answer.held) {
      done(page.held.replace('{email}', answer.email));
      return null;
    }
    return answer;
  });
}

// ---- Signing a screen in by a code (rules 116 to 118) -------------------------------------

// On the screen: a code and its QR code, then asking every few seconds
// whether someone confirmed it.
// showing counts the presses (and Back): an earlier press, its code
// arriving late, starts no second asking that nothing could stop.
let asking, showing = 0;
async function showCode() {
  clearInterval(asking);
  const mine = ++showing;
  $('error').textContent = '';
  try {
    const got = await checked('/api/v1/device/start', {});
    if (mine !== showing) return;
    $('device-address').textContent = got.address;
    $('device-code').textContent = got.code;
    const qr = $('device-qr');
    qr.setAttribute('viewBox', `0 0 ${got.qr.size} ${got.qr.size}`);
    qr.firstElementChild.setAttribute('d', got.qr.path);
    // The code takes the password form's place, not a place below it.
    const title = $('signin-title');
    if (title.dataset.title === undefined) title.dataset.title = title.textContent;
    title.textContent = title.dataset.device;
    title.classList.add('centered');
    $('signin').hidden = true;
    $('unconfirmed').hidden = true;
    $('device-start').hidden = true;
    $('device-again').hidden = true;
    // A new code waits again, whatever the last one ended with.
    const status = $('device-status');
    if (status.dataset.waiting === undefined) status.dataset.waiting = status.textContent;
    status.textContent = status.dataset.waiting;
    $('device').hidden = false;
    $('device').closest('.device').classList.add('alone');
    takeFocus(title);
    asking = setInterval(async () => {
      try {
        const res = await fetch('/api/v1/device/check', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ return: page.return }),
        });
        const answer = await res.json();
        if (mine !== showing) return; // asked before Back, or before a new code
        if (answer.next) {
          clearInterval(asking);
          go(answer.next);
        } else if (res.status === 404) {
          // The code is over; anything else (the network, too many asks)
          // passes, and it asks again.
          clearInterval(asking);
          $('device-status').textContent = answer.detail || page.failed;
          $('device-again').hidden = false;
          $('device-again').focus();
        }
      } catch {
        // The network: next time.
      }
    }, 3000);
  } catch (err) {
    if (mine === showing) $('error').textContent = err.message;
  }
}
on('device-start', 'click', showCode);
on('device-again', 'click', showCode);
// Back to the password: the code stops being asked about.
on('device-back', 'click', () => {
  clearInterval(asking);
  showing++;
  const title = $('signin-title');
  title.textContent = title.dataset.title !== undefined ? title.dataset.title : title.textContent;
  title.classList.remove('centered');
  $('device').hidden = true;
  $('device').closest('.device').classList.remove('alone');
  $('device-start').hidden = false;
  $('signin').hidden = false;
  $('email').focus();
});

// Elsewhere, signed in: the code, typed or brought by the QR code's
// address, then what confirming does, then confirming.
let code = '';
run($('link'), async () => {
  code = $('code').value;
  const screen = await post('/api/v1/device/look', { code });
  const when = screen.minutes < 1 ? page.now : page.ago.replace('{n}', screen.minutes);
  $('link-ask').textContent = page.ask.replace('{device}', screen.device || '?')
    .replace('{when}', when).replace('{email}', page.email);
  $('link').hidden = true;
  $('link-confirm').hidden = false;
  $('link-confirm').querySelector('button').focus();
  return null;
});
run($('link-confirm'), async () => {
  await post('/api/v1/device/confirm', { code });
  try { sessionStorage.removeItem('overfin-link-code'); } catch { /* nothing kept */ }
  done(page.linked);
  return null;
});
on('link-cancel', 'click', () => {
  $('link-confirm').hidden = true;
  $('link').hidden = false;
  $('code').focus();
});
// The code brought by the address is kept for this tab a few minutes (as
// long as a code works): coming back after choosing a profile on the site,
// it's still there.
const keptCode = 'overfin-link-code';
if ($('link') && !/^#[A-Za-z-]{8,9}$/.test(location.hash)) {
  try {
    const kept = JSON.parse(sessionStorage.getItem(keptCode) || 'null');
    if (kept && Date.now() - kept.at < 10 * 60_000) $('code').value = kept.code;
  } catch { /* nothing kept */ }
}
if ($('link') && /^#[A-Za-z-]{8,9}$/.test(location.hash)) {
  $('code').value = location.hash.slice(1);
  try { sessionStorage.setItem(keptCode, JSON.stringify({ code: $('code').value, at: Date.now() })); } catch { /* not kept */ }
  history.replaceState(null, '', location.pathname);
  $('link').requestSubmit();
}

// ---- A TV's remote ---------------------------------------------------------------
// On a TV the arrows are the only way between fields, as on the site
// (overfin-web's spatial.ts): up and down go to the field, button or link
// before or after, a text field keeping left and right (its cursor), and
// left and right do the same elsewhere. What has the focus is outlined
// (.tv, page.css). A text field stays read-only while the arrows pass over
// it, since a TV opens its keyboard on any field focused that can be
// typed in: OK (or a click) opens it for typing, leaving it closes it
// again. A TV as the site tells one: its browser says so, or the site was
// asked to act as one (?tv=1).
const onTV = /SMART-TV|SmartTV|Tizen|Web0S|webOS|NetCast|BRAVIA|HbbTV|AFT[A-Z]|GoogleTV|Android TV|AndroidTV|OverfinTV/i.test(navigator.userAgent)
  || (() => { try { return localStorage.getItem('overfin-web-tv') === '1'; } catch { return false; } })();
const steps = { ArrowUp: -1, ArrowDown: 1, ArrowLeft: -1, ArrowRight: 1 };
const notText = ['button', 'submit', 'reset', 'checkbox', 'radio', 'image'];
const isText = (el) => el instanceof HTMLTextAreaElement || (el instanceof HTMLInputElement && !notText.includes(el.type));
// typeIn makes a text field editable and focuses it again, which opens the
// keyboard; leaving it for that moment doesn't make it read-only again.
let typing = null;
function typeIn(el) {
  typing = el;
  el.readOnly = false;
  el.blur();
  el.focus();
  typing = null;
}
if (onTV) {
  document.documentElement.classList.add('tv');
  const focused = document.activeElement;
  if (isText(focused)) focused.blur();
  document.querySelectorAll('input, textarea').forEach((el) => { if (isText(el)) el.readOnly = true; });
  if (isText(focused)) focused.focus();
  document.addEventListener('focusout', (e) => { if (isText(e.target) && e.target !== typing) e.target.readOnly = true; });
  document.addEventListener('mousedown', (e) => { if (isText(e.target) && e.target.readOnly) e.target.readOnly = false; });
  document.addEventListener('keydown', (e) => {
    const at = document.activeElement;
    if (e.key === 'Enter' && isText(at) && at.readOnly) {
      e.preventDefault();
      typeIn(at);
      return;
    }
    const step = steps[e.key];
    if (!step || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
    if (isText(at) && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) return;
    const items = Array.from(document.querySelectorAll('a[href], button:not([disabled]), input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled])'))
      .filter((el) => el.getClientRects().length > 0);
    const i = items.indexOf(at);
    const next = i < 0 ? items[0] : items[i + step];
    if (!next) return;
    e.preventDefault();
    next.focus();
  });
}
