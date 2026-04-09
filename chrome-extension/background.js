// Service Worker - 后台脚本

chrome.runtime.onInstalled.addListener(() => {
  console.log('实时字幕插件已安装 v2.0');
  
  // 初始化默认设置
  chrome.storage.local.get(['fontSize', 'showOriginal'], (result) => {
    const defaults = {};
    if (!result.fontSize) defaults.fontSize = 24;
    if (result.showOriginal === undefined) defaults.showOriginal = true;
    
    if (Object.keys(defaults).length > 0) {
      chrome.storage.local.set(defaults);
    }
  });
});

// 监听扩展图标点击
chrome.action.onClicked.addListener((tab) => {
  chrome.tabs.sendMessage(tab.id, { action: 'toggle' });
});
