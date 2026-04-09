# Go 实时字幕客户端

本地 macOS 客户端，配合 Ubuntu 服务端实现：
1. **实时监听系统声音** → WebSocket 流式翻译
2. **上传音频文件** → HTTP 接口翻译并生成字幕
3. **Chrome 浏览器插件** → 网页视频悬浮字幕

---

## 📦 快速开始

### 1. 服务端部署（Ubuntu）

```bash
# 安装 Python 依赖
pip install -r requirements.txt

# 启动服务
python 服务端部署代码.py
```

**环境要求**：
- Python 3.10+
- FFmpeg（音频处理）
- CPU 建议 32 核以上（或 NVIDIA GPU + CUDA）
- 首次启动会自动下载 Whisper 模型

### 2. 客户端编译（macOS）

```bash
# 安装依赖
go mod tidy

# 编译
go build -o subtitle-client .
```

### 3. 配置系统内录（仅 macOS）

macOS 原生不支持系统内录，需要安装虚拟音频设备：

```bash
# 自动安装配置
./setup_audio.sh

# 或手动安装
brew install blackhole-2ch
```

**配置多输出设备**（让声音同时输出到扬声器 + BlackHole）：

1. 打开「音频 MIDI 设置」(Cmd+Space 搜索)
2. 点击 `+` → 创建多输出设备
3. 勾选 `BlackHole 2ch` 和你的扬声器
4. 系统音量输出选择「多输出设备」

### 4. 安装 Chrome 插件（可选）

1. 打开 Chrome → `chrome://extensions/`
2. 开启「开发者模式」
3. 点击「加载已解压的扩展程序」
4. 选择 `chrome-extension/` 目录
5. 扩展图标出现即安装成功

---

## 🚀 使用方式

### 实时监听模式

监听系统声音并实时翻译：

```bash
./subtitle-client stream
```

### 文件上传模式

上传 MP3/WAV 等音频文件，获取翻译字幕：

```bash
# 翻译音频文件
./subtitle-client upload audio.mp3

# 支持绝对路径
./subtitle-client upload /path/to/podcast.wav
```

翻译结果会：
- 显示在终端
- 自动保存为 `.srt` 字幕文件（同目录下）

### 查看音频设备

列出所有可用音频输入设备：

```bash
./subtitle-client devices
```

输出示例：
```
🔊 可用音频输入设备:
─────────────────────────────────────────
⭐ [0] Built-in Microphone
   类型: 🎤 麦克风 | 声道: 1 | 采样率: 44100 Hz

  [1] BlackHole 2ch
   类型: 🎯 系统内录 (推荐) | 声道: 2 | 采样率: 44100 Hz
─────────────────────────────────────────
```

---

## ⚙️ 配置

### 方式一：修改配置文件（推荐）

编辑 `config.json` 文件：

```json
{
  "server": {
    "host": "192.168.3.55",     // 服务端地址
    "port": 8000                 // 服务端端口
  },
  "local": {
    "host": "0.0.0.0",          // 本地监听地址
    "port": 9001                 // 本地监听端口（Chrome 插件连接）
  },
  "audio": {
    "sample_rate": 16000,        // 音频采样率
    "channels": 1,               // 音频声道数
    "buffer_size": 1024          // 音频缓冲大小
  },
  "timeout": {
    "http": "120s",              // HTTP 请求超时
    "websocket_reconnect": "5s", // WebSocket 重连间隔
    "heartbeat": "15s"           // SSE 心跳间隔
  }
}
```

修改配置文件后**无需重新编译**，直接运行即可生效。

### 方式二：命令行参数覆盖

临时覆盖配置（无需修改配置文件）：

```bash
# 指定服务端地址
./subtitle-client stream -server-host 192.168.1.100 -server-port 8000

# 指定本地监听端口
./subtitle-client stream -local-port 9002

# 上传模式指定服务端
./subtitle-client upload audio.mp3 -server-host 10.0.0.5

# 组合使用
./subtitle-client stream -lang ja -server-host 192.168.1.100 -local-port 9002
```

**配置优先级**：命令行参数 > config.json > 代码默认值

### 语言参数

支持强制指定识别语言：

```bash
./subtitle-client stream -lang ja       # 强制日语
./subtitle-client upload audio.mp3 -lang en  # 强制英语
```

支持的语言代码：`zh`（中文）、`en`（英语）、`ja`（日语）、`ko`（韩语）、`fr`（法语）、`de`（德语）、`es`（西班牙语）、`ru`（俄语）等

不指定时自动检测。

---

## 🏗️ 架构说明

```
┌─────────────────┐         ┌──────────────────┐
│   macOS 本地     │         │  Ubuntu 服务端    │
│                 │         │                  │
│  ┌───────────┐  │  HTTP   │  ┌────────────┐  │
│  │ 文件上传  │─────────>│  │ Whisper STT │  │
│  └───────────┘  │         │  │     +      │  │
│                 │         │  │  LLM 翻译   │  │
│  ┌───────────┐  │  WS     │  └────────────┘  │
│  │ 系统声音  │─────────>│                  │
│  │ BlackHole │  │ 流式   │                  │
│  └───────────┘  │────────>│                  │
└────────┬────────┘         └──────────────────┘
         │
         │ SSE (localhost:9001)
         ▼
┌─────────────────┐
│  Chrome 插件     │
│  悬浮字幕        │
└─────────────────┘
```

### 数据流

| 模式 | 协议 | 客户端 → 服务端 | 服务端 → 客户端 |
|------|------|----------------|----------------|
| 实时流 | WebSocket | PCM 音频流 | JSON 字幕 |
| 文件上传 | HTTP POST | 音频文件 | JSON/SRT |
| Chrome 插件 | SSE | - | JSON 字幕 |

---

## 📝 编译

```bash
# 开发运行
go run main.go stream

# 编译二进制
go build -o subtitle-client .

# 交叉编译 (Linux)
GOOS=linux GOARCH=amd64 go build -o subtitle-client-linux .

# 交叉编译 (Windows)
GOOS=windows GOARCH=amd64 go build -o subtitle-client.exe .
```

---

## 🌐 服务端接口

### WebSocket 实时流

```
ws://<host>:8000/ws/stream?lang=<语言代码>
```

- 发送：16kHz/16bit/mono PCM 音频
- 接收：`{"original": "...", "translated": "..."}`

### HTTP 文件上传

```
POST http://<host>:8000/transcribe-file
Form: file=<音频文件>, language=<语言代码>(可选)
```

返回：
```json
{
  "status": "success",
  "srt": "1\n00:00:00,000 --> 00:00:01,234\n译文\n原文\n",
  "segments": [...],
  "info": {"duration": 120.5, "segments_count": 50, "elapsed_seconds": 30.2}
}
```

### 健康检查

```
GET http://<host>:8000/health
```

### 模型管理

```
GET  http://<host>:8000/models/status        # 查看模型状态
POST http://<host>:8000/models/small/unload  # 卸载模型
POST http://<host>:8000/models/unload_idle   # 卸载空闲模型
```

---

## ⚠️ 注意事项

1. **服务端必须运行** - 客户端需要连接服务端 IP:8000
2. **系统内录配置** - macOS 需要 BlackHole 才能监听系统声音
3. **麦克风模式** - 如果没有 BlackHole，可以使用麦克风（效果较差）
4. **Chrome 插件** - 需要本地服务 (localhost:9001) 运行中才能工作

---

## 🐛 故障排除

### WebSocket 连接失败
- 检查服务端是否运行: `curl http://<服务端IP>:8000/docs`
- 检查网络连通性: `ping <服务端IP>`
- 检查防火墙是否开放 8000 端口

### 听不到系统声音
- 确认系统输出已设置为「多输出设备」
- 运行 `./subtitle-client devices` 查看 BlackHole 是否识别
- 尝试重启: `sudo kextunload /Library/Extensions/BlackHole2ch_16ch.kext && sudo kextload /Library/Extensions/BlackHole2ch_16ch.kext`

### Chrome 插件无字幕
- 确认 `./subtitle-client stream` 正在运行
- 检查本地服务: `curl http://localhost:9001/health`
- 重新加载扩展: `chrome://extensions/` → 刷新

### 上传文件失败
- 检查文件格式 (支持 MP3/WAV/OGG 等)
- 检查文件大小 (建议 < 500MB)
- 查看服务端日志

### 模型加载慢
- 首次运行会自动下载 Whisper 模型
- 可使用 `small` 模型快速体验（精度较低但速度快）
- GPU 环境请设置 `DEVICE = "cuda"`
