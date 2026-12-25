// Each data-live list is brought up to date from a fresh copy of the page. An item that stays keeps what is typed into it; only its header is renewed.
// The server says on /events when something changed. A page out of view skips that and catches up as it comes back.
async function refresh() {
  if (document.hidden || !document.querySelector('[data-live]')) return;
  const response = await fetch(location.pathname).catch(() => null);
  if (!response || !response.ok) return;
  const fresh = new DOMParser().parseFromString(await response.text(), 'text/html');
  for (const live of document.querySelectorAll('[data-live]')) {
    const next = fresh.getElementById(live.id);
    if (!next) continue;
    let at = live.firstElementChild;
    for (const item of [...next.children]) {
      const have = item.id && [...live.children].find(child => child.id === item.id);
      if (have) {
        const header = have.querySelector('header');
        if (header.outerHTML !== item.querySelector('header').outerHTML) header.replaceWith(item.querySelector('header'));
        if (have === at) at = at.nextElementSibling; else live.insertBefore(have, at);
      } else if (at && !at.id && at.outerHTML === item.outerHTML) {
        at = at.nextElementSibling;
      } else {
        live.insertBefore(item, at);
      }
    }
    while (at) {
      const gone = at;
      at = at.nextElementSibling;
      gone.remove();
    }
  }
}
document.onvisibilitychange = refresh;
// A form is sent from here, so an error shows just after what was sent, with what was typed kept, until the next send.
function showError(text, near) {
  const error = document.createElement('div');
  // hq writes its reasons as Go errors are written, so each shows as a sentence: a capital first, unless it opens with
  // hq's own name, and a full stop last. What failed, in its own words, follows under Details.
  const wrong = text.indexOf('What went wrong: ');
  const said = (wrong < 0 ? text : text.slice(0, wrong)).trim();
  const opened = said.startsWith('hq ') ? said : said.charAt(0).toUpperCase() + said.slice(1);
  error.className = 'error';
  error.setAttribute('role', 'alert');
  error.textContent = /[.!?]$/.test(opened) ? opened : opened + '.';
  if (wrong >= 0) {
    const more = document.createElement('details'), summary = document.createElement('summary');
    const words = document.createElement('p');
    more.className = 'more';
    summary.textContent = 'Details';
    words.className = 'text';
    words.textContent = text.slice(wrong);
    more.append(summary, words);
    error.append(more);
  }
  if (near) near.after(error); else document.querySelector('main').prepend(error);
}
async function send(url, options, near) {
  document.querySelector('.error')?.remove();
  const response = await fetch(url, options).catch(() => null);
  if (!response) showError('hq could not be reached. Check the connection and try again.', near);
  else if (!response.ok) showError((await response.text()).trim() || response.statusText, near);
  return response && response.ok ? response : null;
}
// Handlers are assigned, not added, so a page written over this one replaces them instead of doubling them.
document.onsubmit = async event => {
  const form = event.target;
  event.preventDefault();
  const fields = new URLSearchParams(new FormData(form, event.submitter));
  const get = form.getAttribute('method') !== 'post';
  const action = form.getAttribute('action');
  const url = get ? action + '?' + fields : action;
  // Until hq answers, which can take minutes, the form shows that it is working.
  form.setAttribute('aria-busy', 'true');
  const response = await send(url, get ? {} : {method: 'POST', body: fields}, form);
  form.removeAttribute('aria-busy');
  if (!response) return;
  // The reply is the page the server sent the form on to, so it is shown as it is rather than loaded again.
  const page = await response.text();
  history[response.url === location.href ? 'replaceState' : 'pushState'](null, '', response.url);
  window.events?.close();
  document.open();
  document.write(page);
  document.close();
};
// A page put in place by a form has no copy of its own in history, so going back or forward loads it.
onpopstate = () => location.reload();
// Turn on notifications subscribes this browser with hq's key, which the button holds, or says why it cannot.
async function subscribe(event) {
  const button = event.currentTarget;
  document.querySelector('.error')?.remove();
  if (!('PushManager' in window)) {
    showError('This browser cannot show notifications from hq. On an iPhone or iPad, add hq to the Home Screen and open it from there.', button);
    return;
  }
  const subscription = await navigator.serviceWorker.register('/sw.js')
    .then(() => navigator.serviceWorker.ready)
    .then(worker => worker.pushManager.subscribe({userVisibleOnly: true, applicationServerKey: button.dataset.key}))
    .catch(() => null);
  if (!subscription) {
    showError(Notification.permission === 'denied'
      ? 'Notifications from hq are blocked in this browser. Allow them in its settings for this site, then tap again.'
      : 'The browser did not turn notifications on. Tap again to try once more.', button);
    return;
  }
  if (await send('/subscribe', {method: 'POST', body: JSON.stringify({...subscription.toJSON(), origin: location.origin})}, button)) location.reload();
}
// This script runs before the page is parsed, so its buttons are wired and its stream opens once the page is.
document.addEventListener('DOMContentLoaded', () => {
  const notify = document.getElementById('notify');
  if (notify) notify.onclick = subscribe;
  window.events?.close();
  if (!document.querySelector('[data-live]')) return;
  window.events = new EventSource('/events');
  window.events.onmessage = refresh;
  // A page that cannot hear from hq says so, as what it shows may be out of date, and catches up once it hears again.
  window.events.onerror = () => {
    let line = document.querySelector('.offline');
    if (!line) {
      line = document.createElement('p');
      line.className = 'offline';
      line.setAttribute('role', 'status');
      document.querySelector('main').prepend(line);
    }
    line.textContent = window.events.readyState === EventSource.CLOSED
      ? 'This page stopped updating. Reload it to see what changed.'
      : 'hq cannot be reached, so this page may be out of date. It updates again once hq answers.';
  };
  window.events.onopen = () => {
    if (!document.querySelector('.offline')) return;
    document.querySelector('.offline').remove();
    refresh();
  };
});
