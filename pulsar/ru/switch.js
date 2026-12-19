;(() => {
  if (typeof document === 'undefined' || window.__aboardLanguageSwitchInstalled) return;
  window.__aboardLanguageSwitchInstalled = true;

  const cookie = 'aboard_lang';
  const language = () => document.cookie.split(';').some(
    (part) => part.trim() === cookie + '=en'
  ) ? 'en' : 'ru';
  const active = language();
  const narrow = window.matchMedia('(max-width: 1023px)');
  const group = document.createElement('div');
  group.id = 'aboard-language-switch';
  group.className = 'aboard-language-switch';
  group.setAttribute('role', 'group');
  group.setAttribute('aria-label', active === 'ru' ? 'Язык интерфейса' : 'Interface language');

  const styles = document.createElement('style');
  styles.textContent = `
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
    .aboard-language-switch-meta > .aboard-language-switch,
    .aboard-language-switch[data-standalone] {
      margin-inline-start: auto;
    }
    @media (pointer: coarse) {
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

  let previousMeta;
  function mount() {
    const wordmark = document.querySelector('header.glass > div > a.wordmark');
    if (!wordmark) return;
    const row = wordmark.parentElement;
    const meta = Array.from(row.children).find(
      (child) => child.classList.contains('max-lg:basis-full')
    );
    const useMeta = narrow.matches && meta
      && Array.from(meta.children).some((child) => child !== group);
    if (previousMeta && previousMeta !== (useMeta ? meta : null)) {
      previousMeta.classList.remove('aboard-language-switch-meta');
    }
    previousMeta = useMeta ? meta : null;
    if (useMeta) {
      meta.classList.add('aboard-language-switch-meta');
      group.removeAttribute('data-standalone');
      if (group.parentElement !== meta) meta.append(group);
      return;
    }

    // The desktop header ends with its account control, when signed in.
    const last = row.lastElementChild === group ? group.previousElementSibling : row.lastElementChild;
    const account = last !== meta && last !== wordmark ? last : null;
    group.toggleAttribute('data-standalone', !account);
    if (group.parentElement !== row || group.nextElementSibling !== account) {
      row.insertBefore(group, account);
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
})();
