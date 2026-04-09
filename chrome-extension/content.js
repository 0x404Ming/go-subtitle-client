// 沉浸式字幕浮窗 - Content Script
(function () {
  'use strict';

  const SERVER_URL = 'http://localhost:9001/stream';
  const RECONNECT_INTERVAL = 3000;

  let eventSource = null;
  let settings = { fontSize: 24, showOriginal: true, opacity: 85 };
  let isDragging = false;
  let dragOffsetX = 0, dragOffsetY = 0;
  let isResizing = false;
  let resizeStartX = 0;
  let resizeStartWidth = 0;

  function init() {
    createUI();
    loadSettings().then(() => {
      applySettings();
      bindEvents();
      startLongPoll();
    });

    chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
      if (msg.action === 'toggle') {
        const el = document.getElementById('subtitle-float');
        if (el) el.style.display = el.style.display === 'none' ? 'block' : 'none';
      }
    });
  }

  function createUI() {
    const container = document.createElement('div');
    container.id = 'subtitle-float';
    container.innerHTML = `
      <div class="subtitle-bar">
        <div class="drag-handle"></div>
        <div class="resize-handle"></div>
        <div class="status"><span class="dot"></span><span class="text">连接中...</span></div>
        <div class="controls">
          <button class="btn settings-btn" title="设置">⚙️</button>
          <button class="btn hide-btn" title="隐藏">✕</button>
        </div>
        <div class="subtitle-content">
          <div class="translated" id="subtitle-translated">等待字幕...</div>
          <div class="original" id="subtitle-original"></div>
        </div>
        <div class="settings-panel" id="settings-panel">
          <div class="setting">
            <label>字幕大小</label>
            <input type="range" id="font-size-slider" min="12" max="48" value="24">
            <span id="font-size-value">24px</span>
          </div>
          <div class="setting">
            <label>浮窗透明度</label>
            <input type="range" id="opacity-slider" min="0" max="100" value="85">
            <span id="opacity-value">85%</span>
          </div>
          <div class="setting">
            <label>显示原文</label>
            <input type="checkbox" id="show-original" checked>
          </div>
        </div>
      </div>
    `;
    document.body.appendChild(container);
  }

  function loadSettings() {
    return new Promise(resolve => {
      chrome.storage.local.get(['fontSize', 'showOriginal', 'opacity'], result => {
        if (result.fontSize) settings.fontSize = result.fontSize;
        if (result.showOriginal !== undefined) settings.showOriginal = result.showOriginal;
        if (result.opacity !== undefined) settings.opacity = result.opacity;
        resolve();
      });
    });
  }

  function saveSetting(key, value) {
    settings[key] = value;
    chrome.storage.local.set({ [key]: value });
  }

  function applySettings() {
    const translated = document.getElementById('subtitle-translated');
    const original = document.getElementById('subtitle-original');
    const slider = document.getElementById('font-size-slider');
    const valueLabel = document.getElementById('font-size-value');
    const checkbox = document.getElementById('show-original');
    const opacitySlider = document.getElementById('opacity-slider');
    const opacityValue = document.getElementById('opacity-value');

    if (translated) translated.style.fontSize = settings.fontSize + 'px';
    if (original) original.style.fontSize = (settings.fontSize - 6) + 'px';
    if (slider) slider.value = settings.fontSize;
    if (valueLabel) valueLabel.textContent = settings.fontSize + 'px';
    if (checkbox) checkbox.checked = settings.showOriginal;
    if (original) original.style.display = settings.showOriginal ? 'block' : 'none';
    
    // 应用透明度
    if (opacitySlider) opacitySlider.value = settings.opacity;
    if (opacityValue) opacityValue.textContent = settings.opacity + '%';
    document.documentElement.style.setProperty('--subtitle-opacity', (settings.opacity / 100).toFixed(2));
  }

  function bindEvents() {
    const bar = document.querySelector('.subtitle-bar');
    const dragHandle = document.querySelector('.drag-handle');
    const resizeHandle = document.querySelector('.resize-handle');
    const settingsBtn = document.querySelector('.settings-btn');
    const hideBtn = document.querySelector('.hide-btn');
    const settingsPanel = document.getElementById('settings-panel');
    const fontSizeSlider = document.getElementById('font-size-slider');
    const fontSizeValue = document.getElementById('font-size-value');
    const opacitySlider = document.getElementById('opacity-slider');
    const opacityValue = document.getElementById('opacity-value');
    const showOriginal = document.getElementById('show-original');

    // 拖拽
    dragHandle.addEventListener('mousedown', e => {
      isDragging = true;
      dragOffsetX = e.clientX - bar.offsetLeft;
      dragOffsetY = e.clientY - bar.offsetTop;
      bar.classList.add('dragging');
      e.preventDefault();
      e.stopPropagation();
    });

    document.addEventListener('mousemove', e => {
      if (isDragging) {
        const container = document.getElementById('subtitle-float');
        container.style.bottom = 'auto';
        container.style.left = (e.clientX - dragOffsetX) + 'px';
        container.style.top = (e.clientY - dragOffsetY) + 'px';
      }
    });

    document.addEventListener('mouseup', () => {
      isDragging = false;
      bar?.classList.remove('dragging');
    });

    // 右下角调整大小
    resizeHandle.addEventListener('mousedown', e => {
      isResizing = true;
      resizeStartX = e.clientX;
      resizeStartWidth = bar.offsetWidth;
      e.preventDefault();
      e.stopPropagation();
    });

    document.addEventListener('mousemove', e => {
      if (isResizing) {
        const deltaX = e.clientX - resizeStartX;
        const newWidth = Math.max(300, Math.min(window.innerWidth * 0.9, resizeStartWidth + deltaX));
        bar.style.width = newWidth + 'px';
      }
    });

    document.addEventListener('mouseup', () => {
      isResizing = false;
    });

    // 设置按钮 - 使用 event delegation 确保能捕获到
    settingsBtn.addEventListener('click', function (e) {
      e.preventDefault();
      e.stopPropagation();
      const panel = document.getElementById('settings-panel');
      if (panel.classList.contains('show')) {
        panel.classList.remove('show');
      } else {
        panel.classList.add('show');
      }
    });

    // 隐藏按钮
    hideBtn.addEventListener('click', function (e) {
      e.preventDefault();
      e.stopPropagation();
      document.getElementById('subtitle-float').style.display = 'none';
    });

    // 字体大小
    fontSizeSlider.addEventListener('input', function (e) {
      const size = parseInt(e.target.value);
      fontSizeValue.textContent = size + 'px';
      document.getElementById('subtitle-translated').style.fontSize = size + 'px';
      document.getElementById('subtitle-original').style.fontSize = (size - 6) + 'px';
      saveSetting('fontSize', size);
    });

    // 浮窗透明度
    opacitySlider.addEventListener('input', function (e) {
      const opacity = parseInt(e.target.value);
      opacityValue.textContent = opacity + '%';
      document.documentElement.style.setProperty('--subtitle-opacity', (opacity / 100).toFixed(2));
      saveSetting('opacity', opacity);
    });

    // 显示原文
    showOriginal.addEventListener('change', function (e) {
      const original = document.getElementById('subtitle-original');
      original.style.display = e.target.checked ? 'block' : 'none';
      saveSetting('showOriginal', e.target.checked);
    });
  }

  function updateStatus(status) {
    const statusEl = document.querySelector('.status');
    const textEl = document.querySelector('.status .text');
    if (!statusEl || !textEl) return;

    statusEl.className = 'status ' + status;
    if (status === 'connected') textEl.textContent = '已连接';
    else if (status === 'error') textEl.textContent = '连接失败';
    else textEl.textContent = '连接中...';
  }

  function updateSubtitle(data) {
    const translated = document.getElementById('subtitle-translated');
    const original = document.getElementById('subtitle-original');

    if (translated) translated.textContent = data.translated || '';
    if (original && data.original && data.original !== data.translated) {
      original.textContent = data.original;
      original.style.display = settings.showOriginal ? 'block' : 'none';
    } else if (original) {
      original.style.display = 'none';
    }
  }

  function startLongPoll() {
    if (eventSource) {
      eventSource.close();
    }

    updateStatus('connecting');
    eventSource = new EventSource(SERVER_URL);

    eventSource.onopen = function () {
      updateStatus('connected');
    };

    eventSource.onmessage = function (e) {
      try {
        const data = JSON.parse(e.data);
        if (data.connected) {
          updateStatus('connected');
          return;
        }
        if (data.translated) {
          updateStatus('connected');
          updateSubtitle(data);
        }
      } catch (err) {
        // SSE 心跳注释消息会触发这里，忽略
      }
    };

    eventSource.onerror = function () {
      updateStatus('error');
      eventSource.close();
      eventSource = null;
      setTimeout(startLongPoll, RECONNECT_INTERVAL);
    };
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
