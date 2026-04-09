// 配置
const SERVER_URL = 'http://localhost:9001/stream';
const RECONNECT_INTERVAL = 3000;
const MAX_RETRIES = 10;

// DOM 元素
const statusEl = document.getElementById('status');
const statusText = statusEl.querySelector('.status-text');
const subtitleTranslated = document.getElementById('subtitleTranslated');
const subtitleOriginal = document.getElementById('subtitleOriginal');
const settingsBtn = document.getElementById('settingsBtn');
const settingsPanel = document.getElementById('settingsPanel');
const fontSizeSlider = document.getElementById('fontSize');
const fontSizeValue = document.getElementById('fontSizeValue');
const showOriginalCheckbox = document.getElementById('showOriginal');
const autoHideCheckbox = document.getElementById('autoHide');
const closeSettingsBtn = document.getElementById('closeSettings');

// 状态
let reconnectTimer = null;
let retryCount = 0;
let longPollRequest = null;
let isConnected = false;

// 初始化
async function init() {
  // 加载设置
  await loadSettings();
  
  // 绑定事件
  bindEvents();
  
  // 开始连接
  connectToServer();
}

// 加载设置
async function loadSettings() {
  const result = await chrome.storage.local.get([
    'fontSize',
    'showOriginal',
    'autoHide'
  ]);
  
  const fontSize = result.fontSize || 18;
  const showOriginal = result.showOriginal !== false;
  const autoHide = result.autoHide || false;
  
  // 应用设置
  fontSizeSlider.value = fontSize;
  fontSizeValue.textContent = `${fontSize}px`;
  subtitleTranslated.style.fontSize = `${fontSize}px`;
  subtitleOriginal.style.fontSize = `${fontSize - 4}px`;
  subtitleOriginal.classList.toggle('hidden', !showOriginal);
  showOriginalCheckbox.checked = showOriginal;
  autoHideCheckbox.checked = autoHide;
}

// 保存设置
async function saveSetting(key, value) {
  await chrome.storage.local.set({ [key]: value });
}

// 绑定事件
function bindEvents() {
  // 设置按钮
  settingsBtn.addEventListener('click', () => {
    settingsPanel.classList.toggle('active');
  });
  
  // 关闭设置
  closeSettingsBtn.addEventListener('click', () => {
    settingsPanel.classList.remove('active');
  });
  
  // 字体大小
  fontSizeSlider.addEventListener('input', (e) => {
    const size = parseInt(e.target.value);
    fontSizeValue.textContent = `${size}px`;
    subtitleTranslated.style.fontSize = `${size}px`;
    subtitleOriginal.style.fontSize = `${size - 4}px`;
    saveSetting('fontSize', size);
  });
  
  // 显示原文
  showOriginalCheckbox.addEventListener('change', (e) => {
    subtitleOriginal.classList.toggle('hidden', !e.target.checked);
    saveSetting('showOriginal', e.target.checked);
  });
  
  // 自动隐藏
  autoHideCheckbox.addEventListener('change', (e) => {
    saveSetting('autoHide', e.target.checked);
  });
}

// 连接到服务器 (HTTP 长轮询)
function connectToServer() {
  if (longPollRequest) {
    longPollRequest.abort();
  }
  
  updateStatus('connecting');
  statusText.textContent = '连接中...';
  
  // 使用 fetch 进行长轮询
  longPollRequest = new AbortController();
  const signal = longPollRequest.signal;
  
  fetch(SERVER_URL, { signal })
    .then(response => {
      if (!response.ok) {
        throw new Error(`HTTP ${response.status}`);
      }
      return response.json();
    })
    .then(data => {
      retryCount = 0;
      
      // 检查是否是心跳包
      if (data.heartbeat) {
        updateStatus('connected');
        statusText.textContent = '已连接';
        connectToServer(); // 继续轮询
        return;
      }
      
      // 更新字幕
      if (data.translated) {
        isConnected = true;
        updateStatus('connected');
        statusText.textContent = '已连接';
        updateSubtitle(data);
        
        // 继续下一轮轮询
        connectToServer();
      }
    })
    .catch(error => {
      if (signal.aborted) {
        return; // 主动中断,不处理
      }
      
      console.error('连接错误:', error);
      isConnected = false;
      retryCount++;
      
      if (retryCount > MAX_RETRIES) {
        updateStatus('error');
        statusText.textContent = '连接失败,请检查服务是否运行中';
        return;
      }
      
      updateStatus('connecting');
      statusText.textContent = `连接中断,${RECONNECT_INTERVAL / 1000}秒后重试...`;
      
      // 重试
      reconnectTimer = setTimeout(() => {
        connectToServer();
      }, RECONNECT_INTERVAL);
    });
}

// 更新字幕
function updateSubtitle(data) {
  subtitleTranslated.textContent = data.translated || '';
  
  if (data.original && data.original !== data.translated) {
    subtitleOriginal.textContent = data.original;
    subtitleOriginal.style.display = 'block';
  } else {
    subtitleOriginal.style.display = 'none';
  }
}

// 更新状态
function updateStatus(status) {
  statusEl.className = 'status';
  if (status === 'connected') {
    statusEl.classList.add('connected');
  } else if (status === 'error') {
    statusEl.classList.add('error');
  }
}

// 清理
function cleanup() {
  if (longPollRequest) {
    longPollRequest.abort();
    longPollRequest = null;
  }
  
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
}

// 页面卸载时清理
window.addEventListener('beforeunload', cleanup);

// 启动
init();
