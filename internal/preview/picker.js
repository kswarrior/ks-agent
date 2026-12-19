(function () {
  if (window.__ksPreviewPickerInstalled) return
  window.__ksPreviewPickerInstalled = true

  var script = document.currentScript
  var prefix = (script && script.getAttribute('data-ks-prefix')) || ''
  var active = false
  var composing = false
  var selected = null
  var hovered = null
  var host = null
  var shadow = null
  var highlight = null
  var label = null
  var card = null
  var cardLabel = null
  var cardSelector = null
  var cardRect = null
  var cardInput = null
  var cardError = null
  var cursorStyle = null

  var MAX_HTML = 2400
  var MAX_TEXT = 320
  var MAX_ATTR = 400

  function post(message) {
    try {
      if (window.parent && window.parent !== window) window.parent.postMessage(message, '*')
    } catch (err) {
      // parent is unavailable
    }
  }

  function truncate(value, max) {
    var text = String(value == null ? '' : value)
    if (text.length <= max) return text
    return text.slice(0, max - 1) + '…'
  }

  function collapse(value) {
    return String(value == null ? '' : value).replace(/\s+/g, ' ').trim()
  }

  function round(value) {
    return Math.round(value * 10) / 10
  }

  function elementLabel(el) {
    if (!el || el.nodeType !== 1) return ''
    var name = el.tagName.toLowerCase()
    if (el.id) name += '#' + el.id
    var classes = (el.getAttribute('class') || '').trim().split(/\s+/).filter(Boolean)
    for (var i = 0; i < classes.length && i < 2; i++) name += '.' + classes[i]
    return truncate(name, 120)
  }

  function escapeIdent(value) {
    if (window.CSS && typeof window.CSS.escape === 'function') return window.CSS.escape(value)
    return String(value).replace(/[^a-zA-Z0-9_-]/g, function (ch) {
      return '\\' + ch
    })
  }

  function uniqueIdSelector(id) {
    var selector = '#' + escapeIdent(id)
    try {
      return document.querySelectorAll(selector).length === 1 ? selector : null
    } catch (err) {
      return null
    }
  }

  function buildSelector(el) {
    if (!el || el.nodeType !== 1) return ''
    if (el.id) {
      var idSelector = uniqueIdSelector(el.id)
      if (idSelector) return idSelector
    }
    var parts = []
    var node = el
    var depth = 0
    while (node && node.nodeType === 1 && node !== document.documentElement && depth < 16) {
      var part = node.tagName.toLowerCase()
      if (node.id) {
        var shortId = uniqueIdSelector(node.id)
        if (shortId) {
          parts.unshift(shortId)
          return parts.join(' > ')
        }
        part += '#' + escapeIdent(node.id)
      }
      var parent = node.parentElement
      if (parent) {
        var siblings = []
        for (var i = 0; i < parent.children.length; i++) {
          if (parent.children[i].tagName === node.tagName) siblings.push(parent.children[i])
        }
        if (siblings.length > 1) part += ':nth-of-type(' + (siblings.indexOf(node) + 1) + ')'
      }
      parts.unshift(part)
      node = parent
      depth++
    }
    return parts.join(' > ')
  }

  function buildDomPath(el) {
    var parts = []
    var node = el
    while (node && node.nodeType === 1 && node !== document.documentElement) {
      parts.unshift(elementLabel(node))
      node = node.parentElement
    }
    if (parts.length > 14) parts = ['…'].concat(parts.slice(parts.length - 14))
    return truncate(parts.join(' > '), 700)
  }

  function pagePath() {
    var path = location.pathname
    if (prefix) {
      if (path === prefix) path = '/'
      else if (path.indexOf(prefix + '/') === 0) path = path.slice(prefix.length)
    }
    return path + location.search + location.hash
  }

  function pickTarget(target) {
    if (!(target instanceof Element)) target = target && target.parentElement
    if (!(target instanceof Element)) return null
    var interactive = target.closest(
      'button, a[href], input, select, textarea, label, summary, [role="button"], [role="link"], [role="tab"], [role="menuitem"], [role="checkbox"], [role="radio"], [contenteditable="true"]'
    )
    if (interactive) return interactive
    if (target.namespaceURI === 'http://www.w3.org/2000/svg' && target.tagName.toLowerCase() !== 'svg') {
      return target.closest('svg') || target
    }
    return target
  }

  function isHostEvent(event) {
    if (!host || typeof event.composedPath !== 'function') return false
    return event.composedPath().indexOf(host) !== -1
  }

  function attrValue(el, name) {
    var value = el.getAttribute(name)
    return value == null ? '' : value
  }

  function accessibleLabel(el) {
    var aria = collapse(attrValue(el, 'aria-label'))
    if (aria) return truncate(aria, 140)
    var labelledBy = attrValue(el, 'aria-labelledby')
    if (labelledBy) {
      var text = collapse(
        labelledBy
          .split(/\s+/)
          .map(function (id) {
            var node = document.getElementById(id)
            return node ? node.textContent || '' : ''
          })
          .join(' ')
      )
      if (text) return truncate(text, 140)
    }
    var tag = el.tagName.toLowerCase()
    if (tag === 'img') return truncate(collapse(attrValue(el, 'alt')), 140)
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      if (el.labels && el.labels.length) {
        var labelText = collapse(
          Array.prototype.map
            .call(el.labels, function (item) {
              return item.innerText || item.textContent || ''
            })
            .join(' ')
        )
        if (labelText) return truncate(labelText, 140)
      }
      return truncate(collapse(attrValue(el, 'placeholder') || attrValue(el, 'title')), 140)
    }
    return ''
  }

  function computedStyleInfo(el) {
    var style = window.getComputedStyle(el)
    var keys = [
      'display',
      'position',
      'color',
      'backgroundColor',
      'fontFamily',
      'fontSize',
      'fontWeight',
      'lineHeight',
      'padding',
      'margin',
      'border',
      'borderRadius',
      'width',
      'height',
      'opacity'
    ]
    var out = {}
    for (var i = 0; i < keys.length; i++) {
      var key = keys[i]
      var value = style ? style[key] : ''
      if (value) out[key] = truncate(value, 160)
    }
    return out
  }

  function collectElementInfo(el) {
    var tag = el.tagName.toLowerCase()
    var rect = el.getBoundingClientRect()
    var attributes = {}
    var inputType = (attrValue(el, 'type') || '').toLowerCase()
    var count = 0
    for (var i = 0; i < el.attributes.length && count < 24; i++) {
      var attr = el.attributes[i]
      if (attr.name === 'value' && inputType === 'password') continue
      attributes[attr.name] = truncate(attr.value, MAX_ATTR)
      count++
    }
    var text = ''
    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      if (inputType !== 'password' && tag !== 'select' && el.value != null) {
        text = truncate(collapse(el.value), 140)
      }
    }
    if (!text) text = truncate(collapse(el.innerText || el.textContent || ''), MAX_TEXT)
    return {
      page: pagePath(),
      fullUrl: location.href,
      pageTitle: document.title || '',
      tag: tag,
      element: elementLabel(el),
      selector: buildSelector(el),
      domPath: buildDomPath(el),
      text: text,
      label: accessibleLabel(el),
      attributes: attributes,
      computedStyles: computedStyleInfo(el),
      rect: { x: round(rect.left), y: round(rect.top), width: round(rect.width), height: round(rect.height) },
      pageRect: {
        x: round(rect.left + window.scrollX),
        y: round(rect.top + window.scrollY),
        width: round(rect.width),
        height: round(rect.height)
      },
      viewport: {
        width: window.innerWidth,
        height: window.innerHeight,
        scrollX: round(window.scrollX),
        scrollY: round(window.scrollY),
        devicePixelRatio: window.devicePixelRatio || 1
      },
      html: truncate(el.outerHTML || '', MAX_HTML)
    }
  }

  function ensureUI() {
    if (host) return
    host = document.createElement('div')
    host.setAttribute('data-ks-preview-picker', '')
    host.style.cssText = 'all: initial; position: fixed; inset: 0; z-index: 2147483646; pointer-events: none;'
    shadow = host.attachShadow({ mode: 'open' })
    shadow.innerHTML = [
      '<style>',
      ':host { all: initial; }',
      '* { box-sizing: border-box; }',
      '.ks-highlight {',
      '  position: absolute; display: none; pointer-events: none;',
      '  border: 2px solid #4c9aff; border-radius: 3px;',
      '  background: rgba(76, 154, 255, 0.14);',
      '  box-shadow: 0 0 0 1px rgba(0, 0, 0, 0.35), 0 0 0 4px rgba(76, 154, 255, 0.12);',
      '}',
      '.ks-label {',
      '  position: absolute; display: none; max-width: 320px; pointer-events: none;',
      '  padding: 3px 7px; border-radius: 5px; background: #162033; color: #dbe8ff;',
      '  font: 600 11px/1.35 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;',
      '  white-space: nowrap; overflow: hidden; text-overflow: ellipsis;',
      '  box-shadow: 0 4px 14px rgba(0, 0, 0, 0.35);',
      '}',
      '.ks-card {',
      '  position: absolute; display: none; width: min(380px, calc(100vw - 20px));',
      '  padding: 10px; border-radius: 12px; pointer-events: auto;',
      '  border: 1px solid rgba(124, 156, 214, 0.36); background: #10131c; color: #eef2ff;',
      '  box-shadow: 0 18px 50px rgba(0, 0, 0, 0.55);',
      '  font: 12px/1.4 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;',
      '}',
      '.ks-card-head { display: flex; align-items: flex-start; justify-content: space-between; gap: 8px; }',
      '.ks-card-title { min-width: 0; display: flex; flex-direction: column; gap: 2px; }',
      '.ks-card-kicker { color: #8f9bb3; font-size: 9.5px; font-weight: 700; letter-spacing: 0.07em; text-transform: uppercase; }',
      '.ks-card-el { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: #dbe8ff; font: 600 12px/1.35 ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }',
      '.ks-close { flex: 0 0 auto; width: 24px; height: 24px; padding: 0; border: 0; border-radius: 6px; background: transparent; color: #8f9bb3; font-size: 16px; line-height: 1; cursor: pointer; }',
      '.ks-close:hover { background: rgba(255, 255, 255, 0.08); color: #ffffff; }',
      '.ks-card-meta { display: flex; flex-direction: column; gap: 2px; margin: 6px 0 9px; color: #9aa7bf; font-size: 10.5px; }',
      '.ks-card-selector { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: #b9c6de; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }',
      '.ks-card-rect { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }',
      '.ks-card-row { display: flex; gap: 6px; }',
      '.ks-input { flex: 1; min-width: 0; height: 34px; padding: 0 10px; border: 1px solid #33405a; border-radius: 8px; outline: none; background: #0a0d14; color: #f2f5ff; font: 12px/1.4 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; cursor: text; }',
      '.ks-input:focus { border-color: #4c9aff; box-shadow: 0 0 0 2px rgba(76, 154, 255, 0.18); }',
      '.ks-send { flex: 0 0 auto; height: 34px; padding: 0 12px; border: 0; border-radius: 8px; background: #4c9aff; color: #07101f; font: 700 12px/1 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; cursor: pointer; }',
      '.ks-send:hover { background: #6aadff; }',
      '.ks-card-foot { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-top: 7px; min-height: 14px; }',
      '.ks-error { color: #ff9c9c; font-size: 10.5px; }',
      '.ks-hint { margin-left: auto; color: #7d8aa3; font-size: 10px; text-align: right; }',
      '</style>',
      '<div class="ks-highlight"></div>',
      '<div class="ks-label"></div>',
      '<div class="ks-card" role="dialog" aria-label="Ask AI about selected element">',
      '  <div class="ks-card-head">',
      '    <div class="ks-card-title">',
      '      <span class="ks-card-kicker">Selected element</span>',
      '      <span class="ks-card-el"></span>',
      '    </div>',
      '    <button type="button" class="ks-close" aria-label="Cancel element selection" title="Cancel">×</button>',
      '  </div>',
      '  <div class="ks-card-meta">',
      '    <span class="ks-card-selector"></span>',
      '    <span class="ks-card-rect"></span>',
      '  </div>',
      '  <div class="ks-card-row">',
      '    <input class="ks-input" type="text" maxlength="2000" autocomplete="off" spellcheck="false" placeholder="Tell AI what to change here…" aria-label="Describe the change for this element" />',
      '    <button type="button" class="ks-send">Send</button>',
      '  </div>',
      '  <div class="ks-card-foot">',
      '    <span class="ks-error"></span>',
      '    <span class="ks-hint">Sends exact selector, DOM and position</span>',
      '  </div>',
      '</div>'
    ].join('')

    highlight = shadow.querySelector('.ks-highlight')
    label = shadow.querySelector('.ks-label')
    card = shadow.querySelector('.ks-card')
    cardLabel = shadow.querySelector('.ks-card-el')
    cardSelector = shadow.querySelector('.ks-card-selector')
    cardRect = shadow.querySelector('.ks-card-rect')
    cardInput = shadow.querySelector('.ks-input')
    cardError = shadow.querySelector('.ks-error')

    cardInput.addEventListener('input', function () {
      cardError.textContent = ''
    })
    card.addEventListener('keydown', function (event) {
      event.stopPropagation()
      if (event.key === 'Enter') {
        if (event.isComposing || event.keyCode === 229) return
        event.preventDefault()
        submitSelection()
      }
    })
    card.addEventListener('keyup', function (event) {
      event.stopPropagation()
    })
    card.addEventListener('keypress', function (event) {
      event.stopPropagation()
    })
    card.addEventListener('input', function (event) {
      event.stopPropagation()
    })
    card.addEventListener('pointerdown', function (event) {
      event.stopPropagation()
    })
    card.addEventListener('click', function (event) {
      event.stopPropagation()
      if (event.target.closest('.ks-close')) {
        cancelAndNotify()
        return
      }
      if (event.target.closest('.ks-send')) submitSelection()
    })
    document.documentElement.appendChild(host)
  }

  function drawHighlight(el) {
    if (!highlight || !label) return
    if (!el || !el.isConnected) {
      highlight.style.display = 'none'
      label.style.display = 'none'
      return
    }
    var rect = el.getBoundingClientRect()
    highlight.style.display = 'block'
    highlight.style.left = Math.round(rect.left) + 'px'
    highlight.style.top = Math.round(rect.top) + 'px'
    highlight.style.width = Math.max(1, Math.round(rect.width)) + 'px'
    highlight.style.height = Math.max(1, Math.round(rect.height)) + 'px'
    label.style.display = 'block'
    label.textContent = elementLabel(el)
    var labelHeight = label.offsetHeight || 20
    var left = Math.min(Math.max(6, rect.left), Math.max(6, window.innerWidth - label.offsetWidth - 6))
    var top = rect.top - labelHeight - 6
    if (top < 6) top = Math.min(window.innerHeight - labelHeight - 6, rect.bottom + 6)
    if (top < 6) top = 6
    label.style.left = Math.round(left) + 'px'
    label.style.top = Math.round(top) + 'px'
  }

  function positionCard(el) {
    if (!card || !shadow || !el) return
    var rect = el.getBoundingClientRect()
    var margin = 10
    var viewportW = window.innerWidth
    var viewportH = window.innerHeight
    card.style.display = 'block'
    card.style.visibility = 'hidden'
    var cardW = card.offsetWidth
    var cardH = card.offsetHeight
    var left = rect.left + rect.width / 2 - cardW / 2
    left = Math.min(Math.max(margin, left), Math.max(margin, viewportW - cardW - margin))
    var below = rect.bottom + margin
    var above = rect.top - cardH - margin
    var top = below + cardH <= viewportH - margin ? below : above
    if (top < margin) top = Math.min(Math.max(margin, viewportH - cardH - margin), Math.max(margin, below))
    card.style.left = Math.round(left) + 'px'
    card.style.top = Math.round(top) + 'px'
    card.style.visibility = 'visible'
  }

  function selectElement(el) {
    selected = el
    hovered = el
    composing = true
    cardError.textContent = ''
    cardInput.value = ''
    var info = collectElementInfo(el)
    cardLabel.textContent = info.element || info.tag
    cardSelector.textContent = info.selector
    cardSelector.title = info.domPath
    cardRect.textContent =
      'x ' + info.rect.x + ' · y ' + info.rect.y + ' · ' + Math.round(info.rect.width) + '×' + Math.round(info.rect.height) + ' px'
    drawHighlight(el)
    positionCard(el)
    try {
      window.focus()
      cardInput.focus({ preventScroll: true })
    } catch (err) {
      cardInput.focus()
    }
  }

  function activate() {
    if (active) return
    active = true
    composing = false
    selected = null
    hovered = null
    ensureUI()
    card.style.display = 'none'
    highlight.style.display = 'none'
    label.style.display = 'none'
    cardInput.value = ''
    cardError.textContent = ''
    if (!cursorStyle) {
      cursorStyle = document.createElement('style')
      cursorStyle.setAttribute('data-ks-preview-picker-style', '')
      cursorStyle.textContent = '*, *::before, *::after { cursor: crosshair !important; }'
      document.documentElement.appendChild(cursorStyle)
    }
  }

  function deactivateLocal() {
    active = false
    composing = false
    selected = null
    hovered = null
    if (highlight) highlight.style.display = 'none'
    if (label) label.style.display = 'none'
    if (card) card.style.display = 'none'
    if (cursorStyle && cursorStyle.parentNode) cursorStyle.parentNode.removeChild(cursorStyle)
    cursorStyle = null
  }

  function cancelAndNotify() {
    var wasActive = active || composing
    deactivateLocal()
    if (wasActive) post({ type: 'ks-preview-pick-cancelled' })
  }

  function submitSelection() {
    if (!selected) return
    var prompt = cardInput.value.trim()
    if (!prompt) {
      cardError.textContent = 'Write what you want AI to change'
      cardInput.focus()
      return
    }
    var element = collectElementInfo(selected)
    deactivateLocal()
    post({ type: 'ks-preview-pick-submit', prompt: truncate(prompt, 2000), element: element })
  }

  function onPointerMove(event) {
    if (!active || composing || isHostEvent(event)) return
    var target = pickTarget(event.target)
    if (!target || target === hovered) return
    hovered = target
    drawHighlight(target)
  }

  function onPointerDown(event) {
    if (!active) return
    if (isHostEvent(event)) return
    if (composing) {
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      return
    }
    var el = pickTarget(event.target)
    if (!el) return
    event.preventDefault()
    event.stopPropagation()
    event.stopImmediatePropagation()
    selectElement(el)
  }

  function suppressPageEvent(event) {
    if (!active || isHostEvent(event)) return
    event.preventDefault()
    event.stopPropagation()
    event.stopImmediatePropagation()
  }

  function onKeyDown(event) {
    if (!active) return
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      event.stopImmediatePropagation()
      cancelAndNotify()
    }
  }

  function onViewportChange() {
    if (!active) return
    if (composing && selected) {
      drawHighlight(selected)
      positionCard(selected)
    } else if (hovered) {
      drawHighlight(hovered)
    }
  }

  document.addEventListener('pointermove', onPointerMove, true)
  document.addEventListener('pointerdown', onPointerDown, true)
  document.addEventListener('mousedown', suppressPageEvent, true)
  document.addEventListener('pointerup', suppressPageEvent, true)
  document.addEventListener('mouseup', suppressPageEvent, true)
  document.addEventListener('click', suppressPageEvent, true)
  document.addEventListener('auxclick', suppressPageEvent, true)
  document.addEventListener('dblclick', suppressPageEvent, true)
  document.addEventListener('submit', suppressPageEvent, true)
  document.addEventListener('keydown', onKeyDown, true)
  document.addEventListener('scroll', onViewportChange, true)
  window.addEventListener('resize', onViewportChange)

  window.addEventListener('message', function (event) {
    if (event.source !== window.parent) return
    var data = event.data
    if (!data || typeof data !== 'object') return
    if (data.type !== 'ks-preview-pick') return
    if (data.active) activate()
    else deactivateLocal()
  })

  post({ type: 'ks-preview-pick-ready' })
})()
