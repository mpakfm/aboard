;(({ github, docs }) => {
  if (typeof document === 'undefined' || window.__aboardLanguageSwitchInstalled) return;
  window.__aboardLanguageSwitchInstalled = true;

  const cookie = 'aboard_lang';
  const language = () => document.cookie.split(';').some(
    (part) => part.trim() === cookie + '=en'
  ) ? 'en' : 'ru';
  const active = language();
  const text = (ru, en) => active === 'ru' ? ru : en;
  const narrow = window.matchMedia('(max-width: 1023px)');
  const controls = document.createElement('div');
  controls.className = 'aboard-header-controls';
  const group = document.createElement('div');
  group.id = 'aboard-language-switch';
  group.className = 'aboard-language-switch';
  group.setAttribute('role', 'group');
  group.setAttribute('aria-label', active === 'ru' ? 'Язык интерфейса' : 'Interface language');

  const styles = document.createElement('style');
  styles.textContent = `
    .aboard-header-controls {
      display: inline-flex;
      flex: 0 0 auto;
      align-items: center;
      gap: 4px;
      max-inline-size: 100%;
    }
    .aboard-header-link {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: 4px;
      min-inline-size: 36px;
      min-block-size: 36px;
      padding-inline: 5px;
      border-radius: var(--radius-control, 8px);
      color: var(--muted, CanvasText);
      text-decoration: none;
    }
    .aboard-header-link:hover {
      background: var(--hover, ButtonFace);
      color: var(--ink, CanvasText);
    }
    .aboard-header-link:focus-visible {
      outline: 2px solid currentColor;
      outline-offset: -2px;
    }
    .aboard-header-link svg {
      flex: none;
    }
    .aboard-server-version {
      max-inline-size: min(18ch, 25vw);
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
      font: 550 11px/1.2 system-ui, sans-serif;
      font-variant-numeric: tabular-nums;
    }
    .aboard-language-switch {
      display: inline-flex;
      flex: 0 0 auto;
      align-items: center;
      padding: 2px;
      border: 1px solid var(--rule, GrayText);
      border-radius: 999px;
      background: var(--surface, Canvas);
      color: var(--ink, CanvasText);
      font: 650 12px/1 system-ui, sans-serif;
    }
    .aboard-language-switch > button {
      appearance: none;
      min-width: 32px;
      min-height: 28px;
      padding: 0 6px;
      border: 0;
      border-radius: 999px;
      background: transparent;
      color: inherit;
      font: inherit;
      cursor: pointer;
    }
    .aboard-language-switch > button:hover,
    .aboard-language-switch > button[aria-pressed="true"] {
      background: var(--selected, ButtonFace);
    }
    .aboard-language-switch > button:focus-visible {
      outline: 2px solid currentColor;
      outline-offset: -2px;
    }
    .aboard-language-switch > span {
      width: 1px;
      height: 12px;
      margin: 0 2px;
      background: currentColor;
      opacity: .25;
    }
    .aboard-language-switch-meta {
      flex-wrap: wrap;
    }
    .aboard-language-switch-meta > .aboard-header-controls,
    .aboard-header-controls[data-standalone] {
      margin-inline-start: auto;
    }
    @media (max-width: 430px) {
      header.glass > div > .aboard-header-controls {
        order: 1;
        margin-inline-start: auto;
      }
      .aboard-header-github {
        flex-direction: column;
        gap: 1px;
      }
    }
    @media (pointer: coarse) {
      .aboard-header-link {
        min-inline-size: 40px;
        min-block-size: 40px;
      }
      .aboard-language-switch > button {
        min-width: 37px;
        min-height: 36px;
      }
    }
  `;

  function hasDraft() {
    if (document.querySelector('.draft-files, .brief[data-editing="true"]')) return true;
    const fields = document.querySelectorAll('textarea,input,select,[contenteditable="true"]');
    return Array.from(fields).some((field) => {
      if (field.matches(':disabled,[readonly]') || !field.getClientRects().length) return false;
      if (field.matches('[contenteditable]')) return Boolean(field.textContent.trim());
      if (field.matches('select')) {
        return Array.from(field.options).some((item) => item.selected !== item.defaultSelected)
          && !field.options[0]?.selected;
      }
      switch (field.type) {
        case 'button':
        case 'submit':
        case 'reset':
        case 'hidden':
          return false;
        case 'checkbox':
        case 'radio':
          return field.checked !== field.defaultChecked;
        case 'file':
          return Boolean(field.files?.length);
        default:
          return Boolean(field.value);
      }
    });
  }

  function changeLanguage(next) {
    if (next === active) return;
    if (hasDraft() && !window.confirm(active === 'ru'
      ? 'После смены языка страница перезагрузится. Несохранённые изменения могут пропасть. Продолжить?'
      : 'Changing the language reloads the page. Unsaved changes may be lost. Continue?')) return;

    document.cookie = cookie + '=' + next + '; Max-Age=31536000; Path=/; Secure; SameSite=Strict';
    if (language() !== next) {
      window.alert(active === 'ru'
        ? 'Браузер не сохранил выбор языка.'
        : 'The browser could not save your language choice.');
      return;
    }
    window.location.reload();
  }

  const divider = document.createElement('span');
  divider.setAttribute('aria-hidden', 'true');
  for (const [code, label] of [['ru', 'Русский'], ['en', 'English']]) {
    const button = document.createElement('button');
    button.type = 'button';
    button.lang = code;
    button.textContent = code.toUpperCase();
    button.setAttribute('aria-label', label);
    button.setAttribute('aria-pressed', String(active === code));
    button.onclick = () => changeLanguage(code);
    group.append(button);
    if (code === 'ru') group.append(divider);
  }

  function externalLink(url, name, icon) {
    const link = document.createElement('a');
    link.className = 'aboard-header-link';
    link.href = url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.title = name;
    link.setAttribute('aria-label', name);
    link.innerHTML = icon;
    return link;
  }

  const githubLabel = text('Репозиторий на GitHub', 'Repository on GitHub');
  const githubLink = externalLink(github, githubLabel, `<svg aria-hidden="true" focusable="false" width="17" height="17" viewBox="0 0 16 16" fill="currentColor"><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82A7.65 7.65 0 0 1 8 3.86c.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z"/></svg>`);
  githubLink.classList.add('aboard-header-github');
  const docsLink = externalLink(docs, text('Документация форка', 'Fork documentation'), `<svg aria-hidden="true" focusable="false" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M12 7c-2-2-5-3-9-3v14c4 0 7 1 9 3 2-2 5-3 9-3V4c-4 0-7 1-9 3v14"/></svg>`);
  controls.append(group, githubLink, docsLink);

  async function loadVersion() {
    try {
      const response = await fetch('/v1/info', { credentials: 'omit', cache: 'no-store', redirect: 'error' });
      if (!response.ok) return;
      const info = await response.json();
      const version = typeof info?.version === 'string' ? info.version.trim() : '';
      if (!version) return;
      const value = document.createElement('span');
      value.className = 'aboard-server-version';
      value.textContent = version;
      const label = `${githubLabel} · ${text('Версия сервера', 'Server version')} ${version}`;
      githubLink.title = label;
      githubLink.setAttribute('aria-label', label);
      githubLink.append(value);
    } catch {
      // The public links also work when the server does not report its version.
    }
  }

  let versionRequested = false;
  let previousMeta;
  function mount() {
    const wordmark = document.querySelector('header.glass > div > a.wordmark');
    if (!wordmark) return;
    const row = wordmark.parentElement;
    const meta = Array.from(row.children).find(
      (child) => child.classList.contains('max-lg:basis-full')
    );
    const useMeta = narrow.matches && meta
      && (row.querySelector(':scope > h1') || Array.from(meta.children).some((child) => child !== controls));
    if (!versionRequested) {
      versionRequested = true;
      void loadVersion();
    }
    if (previousMeta && previousMeta !== (useMeta ? meta : null)) {
      previousMeta.classList.remove('aboard-language-switch-meta');
    }
    previousMeta = useMeta ? meta : null;
    if (useMeta) {
      meta.classList.add('aboard-language-switch-meta');
      controls.removeAttribute('data-standalone');
      if (controls.parentElement !== meta) meta.append(controls);
      return;
    }

    // The desktop header ends with its account control, when signed in.
    const last = row.lastElementChild === controls ? controls.previousElementSibling : row.lastElementChild;
    const account = last !== meta && last !== wordmark ? last : null;
    controls.toggleAttribute('data-standalone', !account);
    if (controls.parentElement !== row || controls.nextElementSibling !== account) {
      row.insertBefore(controls, account);
    }
  }

  function start() {
    document.head.append(styles);
    mount();
    let frame = 0;
    new MutationObserver(() => {
      if (frame) return;
      frame = requestAnimationFrame(() => {
        frame = 0;
        mount();
      });
    }).observe(document.body, { childList: true, subtree: true });
    narrow.addEventListener('change', mount);
  }

  if (document.readyState === 'complete') start();
  else window.addEventListener('load', start, { once: true });
})
