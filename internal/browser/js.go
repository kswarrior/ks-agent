package browser

// jsDOMHelpers is a compact, dependency-free DOM helper library prepended to
// every evaluated page script. It gives tool implementations stable element
// targeting (selector, visible text, role/name, label/placeholder/name, or
// coordinates), stable generated selectors, element metadata, and form
// utilities that work with both plain DOM and React-style controlled inputs.
const jsDOMHelpers = `
const __ks = (() => {
  const clean = (value) => String(value == null ? '' : value).replace(/\s+/g, ' ').trim();
  const esc = (value) => {
    if (window.CSS && CSS.escape) return CSS.escape(String(value));
    return String(value).replace(/[^a-zA-Z0-9_-]/g, (ch) => '\\' + ch);
  };
  const attrEsc = (value) => String(value).replace(/\\/g, '\\\\').replace(/"/g, '\\"');
  const visible = (el) => {
    if (!el || el.nodeType !== 1) return false;
    if (el.hidden) return false;
    const style = getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden' || style.visibility === 'collapse') return false;
    if (parseFloat(style.opacity || '1') === 0) return false;
    const rect = el.getBoundingClientRect();
    if (rect.width < 1 || rect.height < 1) return false;
    return true;
  };
  const selector = (el) => {
    if (!el || el.nodeType !== 1) return '';
    if (el.id) return '#' + esc(el.id);
    const testid = el.getAttribute('data-testid') || el.getAttribute('data-test');
    if (testid) return el.tagName.toLowerCase() + '[data-testid="' + attrEsc(testid) + '"]';
    const tag = el.tagName.toLowerCase();
    const name = el.getAttribute('name');
    if (name && ['input','select','textarea','button','form'].includes(tag)) {
      const sel = tag + '[name="' + attrEsc(name) + '"]';
      try { if (document.querySelectorAll(sel).length === 1) return sel; } catch (e) {}
    }
    const aria = el.getAttribute('aria-label');
    if (aria) {
      const sel = tag + '[aria-label="' + attrEsc(aria) + '"]';
      try { if (document.querySelectorAll(sel).length === 1) return sel; } catch (e) {}
    }
    const ph = el.getAttribute('placeholder');
    if (ph) {
      const sel = tag + '[placeholder="' + attrEsc(ph) + '"]';
      try { if (document.querySelectorAll(sel).length === 1) return sel; } catch (e) {}
    }
    if (el.classList && el.classList.length) {
      const classes = Array.from(el.classList).filter((c) => /^[a-zA-Z][\w-]*$/.test(c)).slice(0, 2);
      if (classes.length) {
        const sel = tag + '.' + classes.map(esc).join('.');
        try { if (document.querySelectorAll(sel).length === 1) return sel; } catch (e) {}
      }
    }
    const parts = [];
    let node = el;
    while (node && node.nodeType === 1 && node !== document.documentElement && parts.length < 10) {
      let part = node.tagName.toLowerCase();
      const parent = node.parentElement;
      if (parent) {
        const siblings = Array.from(parent.children).filter((child) => child.tagName === node.tagName);
        if (siblings.length > 1) part += ':nth-of-type(' + (siblings.indexOf(node) + 1) + ')';
      }
      parts.unshift(part);
      const candidate = parts.join(' > ');
      try { if (document.querySelectorAll(candidate).length === 1) return candidate; } catch (e) {}
      node = parent;
    }
    return parts.join(' > ');
  };
  const isInteractive = (el) => {
    if (!el || el.nodeType !== 1) return false;
    const tag = el.tagName.toLowerCase();
    if (['a','button','input','select','textarea','summary','option','label'].includes(tag)) return true;
    if (el.isContentEditable) return true;
    const role = (el.getAttribute('role') || '').toLowerCase();
    if (['button','link','checkbox','radio','textbox','combobox','listbox','menuitem','tab','switch','searchbox','option','menuitemcheckbox','menuitemradio'].includes(role)) return true;
    if (el.hasAttribute('onclick')) return true;
    return false;
  };
  const textOf = (el) => {
    if (!el || el.nodeType !== 1) return '';
    if (el.tagName === 'INPUT') {
      const type = (el.getAttribute('type') || 'text').toLowerCase();
      if (['button','submit','reset'].includes(type)) return clean(el.value || el.getAttribute('aria-label') || el.getAttribute('title') || '');
      return clean(el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('placeholder') || '');
    }
    return clean(el.innerText || el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('alt') || '');
  };
  const fieldLabel = (el) => {
    if (!el) return '';
    if (el.labels && el.labels.length) {
      const label = Array.from(el.labels).map((item) => clean(item.innerText)).filter(Boolean).join(' ');
      if (label) return label;
    }
    const labelledBy = el.getAttribute('aria-labelledby');
    if (labelledBy) {
      const text = labelledBy.split(/\s+/).map((id) => {
        const node = document.getElementById(id);
        return node ? clean(node.innerText) : '';
      }).filter(Boolean).join(' ');
      if (text) return text;
    }
    return clean(el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.getAttribute('name') || el.id || '');
  };
  const resolve = (args) => {
    args = args || {};
    let el = null;
    if (args.selector) {
      let list;
      try { list = Array.from(document.querySelectorAll(args.selector)); } catch (e) { throw new Error('Invalid selector: ' + args.selector); }
      const includeHidden = args.include_hidden === true || args.visible === false;
      const filtered = includeHidden ? list : list.filter(visible);
      // An explicit CSS selector should still resolve hidden/zero-size elements
      // (callers that require visibility, such as click, check meta.visible and
      // report a precise error). Text/role locators remain visibility-filtered.
      const pool = filtered.length ? filtered : list;
      const index = Number.isFinite(Number(args.index)) ? Number(args.index) : 0;
      el = pool[index] || null;
      if (!el) {
        throw new Error('No element matched selector "' + args.selector + '"' + (pool.length ? ' at index ' + index + ' (found ' + pool.length + ')' : ''));
      }
    } else if (args.x != null && args.y != null) {
      el = document.elementFromPoint(Number(args.x), Number(args.y));
      if (!el) throw new Error('No element at coordinates (' + args.x + ', ' + args.y + ')');
    } else if (args.text) {
      const wanted = clean(args.text).toLowerCase();
      const exact = args.exact !== false;
      const candidates = Array.from(document.querySelectorAll('a,button,[role="button"],[role="link"],input[type="button"],input[type="submit"],input[type="reset"],label,summary,[onclick],h1,h2,h3,h4,h5,h6,span,div,li,td,th,p'))
        .filter(visible);
      let matches = candidates.filter((item) => {
        const value = textOf(item).toLowerCase();
        return value && (exact ? value === wanted : value.includes(wanted));
      });
      if (matches.length > 1) {
        const interactive = matches.filter(isInteractive);
        if (interactive.length) matches = interactive;
        matches.sort((a, b) => {
          const ra = a.getBoundingClientRect();
          const rb = b.getBoundingClientRect();
          return (ra.width * ra.height) - (rb.width * rb.height);
        });
      }
      const index = Number.isFinite(Number(args.index)) ? Number(args.index) : 0;
      el = matches[index] || null;
      if (!el) throw new Error('No visible element with text "' + args.text + '"');
    } else if (args.role) {
      const role = String(args.role).toLowerCase();
      const name = clean(args.name || args.text || '').toLowerCase();
      let matches = Array.from(document.querySelectorAll('a[href],button,input,select,textarea,h1,h2,h3,h4,h5,h6,img,nav,main,header,footer,form,table,ul,ol,li,[role],[tabindex]'))
        .filter(visible)
        .filter((item) => roleOf(item) === role);
      if (name) {
        matches = matches.filter((item) => {
          const value = clean(textOf(item) + ' ' + (item.getAttribute('aria-label') || '') + ' ' + (item.getAttribute('title') || '')).toLowerCase();
          return value.includes(name);
        });
      }
      const index = Number.isFinite(Number(args.index)) ? Number(args.index) : 0;
      el = matches[index] || null;
      if (!el) throw new Error('No visible ' + role + ' element' + (name ? ' named "' + (args.name || args.text) + '"' : ''));
    } else if (args.label || args.placeholder || args.name) {
      const needle = clean(args.label || args.placeholder || args.name).toLowerCase();
      const fields = Array.from(document.querySelectorAll('input,textarea,select,[contenteditable="true"],[role="textbox"],[role="combobox"],[role="searchbox"]')).filter(visible);
      el = fields.find((item) => {
        if (args.label) {
          if (fieldLabel(item).toLowerCase().includes(needle)) return true;
        }
        if (args.placeholder && clean(item.getAttribute('placeholder') || '').toLowerCase().includes(needle)) return true;
        if (args.name) {
          const nm = (item.getAttribute('name') || item.id || '').toLowerCase();
          if (nm === needle || nm.includes(needle)) return true;
        }
        return false;
      }) || null;
      if (!el) throw new Error('No visible field matched ' + JSON.stringify({ label: args.label, placeholder: args.placeholder, name: args.name }));
    } else {
      throw new Error('Provide selector, text, role/name, label, placeholder, name, or x/y coordinates');
    }
    try { el.scrollIntoView({ block: 'center', inline: 'center' }); } catch (e) {}
    return el;
  };
  const rectOf = (el) => {
    const r = el.getBoundingClientRect();
    return { x: r.left, y: r.top, width: r.width, height: r.height, cx: r.left + r.width / 2, cy: r.top + r.height / 2 };
  };
  const fieldInfo = (el) => {
    if (!el || el.nodeType !== 1) return null;
    const tag = el.tagName.toLowerCase();
    if (!['input','select','textarea'].includes(tag) && !el.isContentEditable) return null;
    const type = (el.getAttribute('type') || (tag === 'input' ? 'text' : tag === 'button' ? 'submit' : tag)).toLowerCase();
    const name = el.getAttribute('name') || '';
    const id = el.id || '';
    const autocomplete = (el.getAttribute('autocomplete') || '').toLowerCase();
    const sensitive = type === 'password' || /password|passwd|passcode|secret|token|otp|one-time|card|cvv|cvc|cc-|ssn|social|iban|bank|account-number/i.test(name + ' ' + id + ' ' + autocomplete + ' ' + fieldLabel(el));
    return {
      tag,
      type,
      name,
      id,
      label: fieldLabel(el).slice(0, 160),
      placeholder: (el.getAttribute('placeholder') || '').slice(0, 120),
      autocomplete,
      required: !!el.required,
      disabled: !!el.disabled,
      readOnly: !!el.readOnly,
      checked: type === 'checkbox' || type === 'radio' ? !!el.checked : undefined,
      hasValue: type === 'checkbox' || type === 'radio' ? !!el.checked : (tag === 'select' ? !!el.value : (el.isContentEditable ? clean(el.innerText).length > 0 : String(el.value || '').length > 0)),
      multiple: tag === 'select' ? !!el.multiple : undefined,
      options: tag === 'select' ? Array.from(el.options).slice(0, 40).map((opt) => ({ value: opt.value, label: clean(opt.textContent).slice(0, 100), selected: opt.selected, disabled: opt.disabled })) : undefined,
      sensitive,
      contentEditable: !!el.isContentEditable,
      selector: selector(el)
    };
  };
  const formMeta = (form) => {
    if (!form || !form.elements) return null;
    const fields = Array.from(form.elements)
      .filter((el) => el && el.tagName && !['BUTTON','FIELDSET','LEGEND','OUTPUT'].includes(el.tagName))
      .map(fieldInfo)
      .filter(Boolean);
    const buttons = Array.from(form.querySelectorAll('button,input[type="submit"],input[type="button"],input[type="image"]'))
      .filter(visible)
      .map((el) => ({
        text: clean(textOf(el) || el.value || '').slice(0, 120),
        type: (el.getAttribute('type') || (el.tagName === 'BUTTON' ? 'submit' : 'button')).toLowerCase(),
        selector: selector(el)
      }));
    const action = form.getAttribute('action') || '';
    let absoluteAction = action;
    try { absoluteAction = form.action || action; } catch (e) {}
    const method = (form.getAttribute('method') || 'get').toLowerCase();
    const hasSearch = !!form.querySelector('input[type="search"], input[name="q"], input[name="query"], input[name="search_query"], input[name^="search"]');
    const fieldNames = fields.map((item) => (item.name || item.id || item.type || '').toLowerCase());
    const searchLike = (() => {
      const haystack = (absoluteAction + ' ' + location.href + ' ' + (form.id || '') + ' ' + (form.getAttribute('role') || '')).toLowerCase();
      if (/search|query/.test(haystack) && (fields.length <= 4 || hasSearch)) return true;
      if (fields.length === 1 && hasSearch) return true;
      return false;
    })();
    return {
      selector: selector(form),
      action: absoluteAction,
      method,
      id: form.id || '',
      name: form.getAttribute('name') || '',
      fields,
      buttons,
      searchLike,
      sensitive: fields.some((item) => item.sensitive),
      fieldNames
    };
  };
  const meta = (el) => {
    if (!el || el.nodeType !== 1) return null;
    const tag = el.tagName.toLowerCase();
    const type = (el.getAttribute('type') || '').toLowerCase();
    const info = fieldInfo(el);
    const r = rectOf(el);
    let form = null;
    try { form = formMeta(el.form || (el.closest ? el.closest('form') : null)); } catch (e) {}
    const viewport = { width: window.innerWidth || 0, height: window.innerHeight || 0 };
    const inViewport = r.cy >= 0 && r.cy <= viewport.height && r.cx >= 0 && r.cx <= viewport.width;
    return {
      tag,
      type,
      id: el.id || '',
      name: el.getAttribute('name') || '',
      role: el.getAttribute('role') || '',
      classes: typeof el.className === 'string' ? el.className.split(/\s+/).filter(Boolean).slice(0, 8) : [],
      text: clean(textOf(el)).slice(0, 300),
      label: fieldLabel(el).slice(0, 200),
      placeholder: (el.getAttribute('placeholder') || '').slice(0, 120),
      href: tag === 'a' ? (el.href || '') : '',
      title: (el.getAttribute('title') || '').slice(0, 200),
      target: el.getAttribute('target') || '',
      download: el.hasAttribute('download'),
      selector: selector(el),
      rect: { x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height), cx: Math.round(r.cx), cy: Math.round(r.cy) },
      visible: visible(el),
      inViewport,
      disabled: !!el.disabled || el.getAttribute('aria-disabled') === 'true',
      checked: info && info.checked !== undefined ? info.checked : undefined,
      sensitive: info ? info.sensitive : false,
      field: info,
      form
    };
  };
  const setNativeValue = (el, value) => {
    if (el.isContentEditable) {
      el.focus();
      el.textContent = String(value);
      el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: String(value) }));
      el.dispatchEvent(new Event('change', { bubbles: true }));
      el.blur();
      return;
    }
    const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const desc = Object.getOwnPropertyDescriptor(proto, 'value');
    if (desc && desc.set) desc.set.call(el, String(value)); else el.value = String(value);
    el.dispatchEvent(new InputEvent('input', { bubbles: true, inputType: 'insertText', data: String(value) }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const setChecked = (el, desired) => {
    const target = !!desired;
    if (el.tagName === 'INPUT' && el.type === 'radio') {
      if (target && !el.checked) el.click();
      else if (target) { el.checked = true; el.dispatchEvent(new Event('change', { bubbles: true })); }
      return el.checked;
    }
    if (!!el.checked !== target) el.click();
    else {
      el.checked = target;
      el.dispatchEvent(new Event('change', { bubbles: true }));
    }
    return !!el.checked;
  };
  const setSelect = (el, spec) => {
    spec = spec || {};
    const options = Array.from(el.options || []);
    let matched = [];
    if (Array.isArray(spec.values)) {
      matched = options.filter((opt) => spec.values.includes(opt.value) || spec.values.includes(clean(opt.textContent)));
    } else if (spec.value !== undefined && spec.value !== null && spec.value !== '') {
      matched = options.filter((opt) => opt.value === String(spec.value));
    }
    if (!matched.length && (spec.label !== undefined && spec.label !== null && spec.label !== '' || typeof spec === 'string')) {
      const label = clean(spec.label !== undefined ? spec.label : spec).toLowerCase();
      matched = options.filter((opt) => clean(opt.textContent).toLowerCase() === label);
      if (!matched.length) matched = options.filter((opt) => clean(opt.textContent).toLowerCase().includes(label));
    }
    if (!matched.length && spec.index !== undefined && spec.index !== null) {
      const index = Number(spec.index);
      if (index >= 0 && index < options.length) matched = [options[index]];
    }
    if (!matched.length) throw new Error('No matching option in <select>. Available: ' + JSON.stringify(options.slice(0, 30).map((opt) => ({ value: opt.value, label: clean(opt.textContent) }))));
    if (el.multiple) {
      const wanted = new Set(matched);
      options.forEach((opt) => { opt.selected = wanted.has(opt); });
    } else {
      const chosen = matched[0];
      options.forEach((opt) => { opt.selected = opt === chosen; });
      el.value = chosen.value;
    }
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return Array.from(el.selectedOptions || []).filter((opt) => opt.selected).map((opt) => ({ value: opt.value, label: clean(opt.textContent).slice(0, 120) }));
  };
  const fillField = (el, spec) => {
    if (!el) throw new Error('Field not found');
    spec = spec || {};
    if (el.disabled) throw new Error('Field is disabled');
    if (el.readOnly && !el.isContentEditable) throw new Error('Field is read-only');
    const tag = el.tagName.toLowerCase();
    const type = (el.getAttribute('type') || '').toLowerCase();
    if (tag === 'select') {
      const selected = setSelect(el, {
        value: spec.value !== undefined ? spec.value : spec.option_value,
        label: spec.option_label !== undefined ? spec.option_label : spec.value_label,
        index: spec.option_index !== undefined ? spec.option_index : undefined,
        values: spec.values
      });
      return { action: 'select', selected };
    }
    if (tag === 'input' && (type === 'checkbox' || type === 'radio')) {
      const desired = spec.checked !== undefined ? spec.checked : (spec.value !== undefined ? !!spec.value : true);
      return { action: 'check', checked: setChecked(el, desired) };
    }
    if (tag === 'input' && type === 'file') {
      throw new Error('Use browser_upload_file for file inputs');
    }
    const value = spec.value !== undefined ? spec.value : (spec.input_text !== undefined ? spec.input_text : '');
    if (spec.clear === true && !el.isContentEditable) {
      el.focus();
      setNativeValue(el, '');
    }
    el.focus();
    if (spec.select_all === true && !el.isContentEditable && typeof el.select === 'function') el.select();
    setNativeValue(el, value);
    el.dispatchEvent(new Event('blur', { bubbles: true }));
    return { action: 'value', length: String(value).length };
  };
  const resolveField = (selectorOrSpec) => {
    if (typeof selectorOrSpec === 'string') return resolve({ selector: selectorOrSpec });
    return resolve(selectorOrSpec || {});
  };
  const roleOf = (el) => {
    if (!el || el.nodeType !== 1) return '';
    const explicit = (el.getAttribute('role') || '').trim().toLowerCase();
    if (explicit) return explicit.split(/\s+/)[0];
    const tag = el.tagName.toLowerCase();
    const type = (el.getAttribute('type') || '').toLowerCase();
    if (tag === 'a') return el.hasAttribute('href') ? 'link' : '';
    if (tag === 'button') return 'button';
    if (tag === 'input') {
      if (type === 'checkbox') return 'checkbox';
      if (type === 'radio') return 'radio';
      if (type === 'search') return 'searchbox';
      if (type === 'range') return 'slider';
      if (type === 'number') return 'spinbutton';
      if (type === 'button' || type === 'submit' || type === 'reset' || type === 'image') return 'button';
      if (type === 'hidden') return '';
      return 'textbox';
    }
    if (tag === 'textarea') return 'textbox';
    if (tag === 'select') return el.multiple ? 'listbox' : 'combobox';
    if (/^h[1-6]$/.test(tag)) return 'heading';
    if (tag === 'img') return el.hasAttribute('alt') ? 'img' : 'presentation';
    if (tag === 'nav') return 'navigation';
    if (tag === 'main') return 'main';
    if (tag === 'header') return 'banner';
    if (tag === 'footer') return 'contentinfo';
    if (tag === 'form') return 'form';
    if (tag === 'table') return 'table';
    if (tag === 'ul' || tag === 'ol') return 'list';
    if (tag === 'li') return 'listitem';
    if (tag === 'progress') return 'progressbar';
    if (tag === 'meter') return 'meter';
    if (tag === 'label') return '';
    return '';
  };
  return { clean, esc, attrEsc, visible, selector, isInteractive, textOf, fieldLabel, roleOf, resolve, resolveField, rectOf, fieldInfo, formMeta, meta, setNativeValue, setChecked, setSelect, fillField };
})();
`
