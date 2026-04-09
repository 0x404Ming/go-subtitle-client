package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gordonklaus/portaudio"
	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

// ================= 配置管理 =================

type Config struct {
	Server  ServerConfig  `json:"server"`
	Local   LocalConfig   `json:"local"`
	Audio   AudioConfig   `json:"audio"`
	Timeout TimeoutConfig `json:"timeout"`
}

type ServerConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type LocalConfig struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type AudioConfig struct {
	SampleRate int `json:"sample_rate"`
	Channels   int `json:"channels"`
	BufferSize int `json:"buffer_size"`
}

type TimeoutConfig struct {
	HTTP                string `json:"http"`
	WebSocketReconnect  string `json:"websocket_reconnect"`
	Heartbeat           string `json:"heartbeat"`
}

var (
	// 全局配置变量
	globalConfig *Config
	
	// 运行时计算的地址
	ServerURL string
	UploadURL string
)

// loadConfig 从 config.json 加载配置
func loadConfig() (*Config, error) {
	configPath := "config.json"
	
	// 如果配置文件不存在，返回默认配置
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		fmt.Println("⚠️ 配置文件 config.json 不存在，使用默认配置")
		return getDefaultConfig(), nil
	}
	
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %v", err)
	}
	
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %v", err)
	}
	
	return &config, nil
}

// getDefaultConfig 返回默认配置
func getDefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host: "192.168.3.55",
			Port: 8000,
		},
		Local: LocalConfig{
			Host: "0.0.0.0",
			Port: 9001,
		},
		Audio: AudioConfig{
			SampleRate: 16000,
			Channels:   1,
			BufferSize: 1024,
		},
		Timeout: TimeoutConfig{
			HTTP:               "120s",
			WebSocketReconnect: "5s",
			Heartbeat:          "15s",
		},
	}
}

// applyConfigToGlobals 将配置应用到全局变量
func applyConfigToGlobals(config *Config) {
	ServerURL = fmt.Sprintf("ws://%s:%d/ws/stream", config.Server.Host, config.Server.Port)
	UploadURL = fmt.Sprintf("http://%s:%d/transcribe-file", config.Server.Host, config.Server.Port)
}


type Response struct {
	Original   string `json:"original"`
	Translated string `json:"translated"`
	Status     string `json:"status"`
}

type UploadResponse struct {
	Status   string   `json:"status"`
	SRT      string   `json:"srt"`
	Info     FileInfo `json:"info"`
	Segments []Segment `json:"segments"`
	
	// 向后兼容旧格式
	Original   string `json:"original"`
	Translated string `json:"translated"`
}

type FileInfo struct {
	Duration      float64 `json:"duration"`
	SegmentsCount int     `json:"segments_count"`
	ElapsedSeconds float64 `json:"elapsed_seconds"`
}

type Segment struct {
	Start      float64 `json:"start"`
	End        float64 `json:"end"`
	Original   string  `json:"original"`
	Translated string  `json:"translated"`
}

func main() {
	// 加载配置文件
	var err error
	globalConfig, err = loadConfig()
	if err != nil {
		log.Fatalf("❌ %v", err)
	}
	applyConfigToGlobals(globalConfig)
	
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	command := os.Args[1]

	switch command {
	case "stream":
		// 解析 stream 模式的参数
		streamCmd := flag.NewFlagSet("stream", flag.ExitOnError)
		lang := streamCmd.String("lang", "", "强制指定识别语言 (如 zh, en, ja)")
		serverHost := streamCmd.String("server-host", "", "服务端地址 (覆盖配置文件)")
		serverPort := streamCmd.Int("server-port", 0, "服务端端口 (覆盖配置文件)")
		localHost := streamCmd.String("local-host", "", "本地监听地址 (覆盖配置文件)")
		localPort := streamCmd.Int("local-port", 0, "本地监听端口 (覆盖配置文件)")
		streamCmd.Parse(os.Args[2:])
		
		// 应用命令行覆盖
		applyOverrides(*serverHost, *serverPort, *localHost, *localPort)
		
		runStreamMode(*lang)
	case "upload":
		// 解析 upload 模式的参数
		uploadCmd := flag.NewFlagSet("upload", flag.ExitOnError)
		lang := uploadCmd.String("lang", "", "强制指定识别语言 (如 zh, en, ja)")
		serverHost := uploadCmd.String("server-host", "", "服务端地址 (覆盖配置文件)")
		serverPort := uploadCmd.Int("server-port", 0, "服务端端口 (覆盖配置文件)")
		uploadCmd.Parse(os.Args[2:])

		if uploadCmd.NArg() < 1 {
			fmt.Println("❌ 错误: 上传模式需要指定文件路径")
			fmt.Println("用法: ./subtitle-client upload <文件路径> [-lang <语言代码>]")
			os.Exit(1)
		}
		
		// 应用命令行覆盖
		applyOverrides(*serverHost, *serverPort, "", 0)
		
		filePath := uploadCmd.Arg(0)
		runUploadMode(filePath, *lang)
	case "devices":
		listDevices()
	default:
		fmt.Printf("❌ 未知命令: %s\n", command)
		printUsage()
		os.Exit(1)
	}
}

// applyOverrides 应用命令行参数覆盖
func applyOverrides(serverHost string, serverPort int, localHost string, localPort int) {
	if serverHost != "" {
		globalConfig.Server.Host = serverHost
	}
	if serverPort > 0 {
		globalConfig.Server.Port = serverPort
	}
	if localHost != "" {
		globalConfig.Local.Host = localHost
	}
	if localPort > 0 {
		globalConfig.Local.Port = localPort
	}
	
	// 重新计算 URL
	applyConfigToGlobals(globalConfig)
}

func printUsage() {
	fmt.Println("🎬 Go 实时字幕客户端")
	fmt.Println()
	fmt.Println("配置文件: config.json (修改地址无需重新编译)")
	fmt.Println()
	fmt.Println("用法:")
	fmt.Println("  ./subtitle-client stream                          # 实时监听系统声音")
	fmt.Println("  ./subtitle-client stream -lang <语言代码>         # 强制指定识别语言")
	fmt.Println("  ./subtitle-client stream -server-host <地址>      # 指定服务端地址")
	fmt.Println("  ./subtitle-client stream -local-port <端口>       # 指定本地监听端口")
	fmt.Println("  ./subtitle-client upload <文件路径>               # 上传音频文件翻译")
	fmt.Println("  ./subtitle-client upload <文件路径> -lang <语言>  # 上传并强制指定语言")
	fmt.Println("  ./subtitle-client devices                          # 列出所有音频设备")
	fmt.Println()
	fmt.Println("示例:")
	fmt.Println("  ./subtitle-client stream")
	fmt.Println("  ./subtitle-client stream -lang ja")
	fmt.Println("  ./subtitle-client stream -server-host 192.168.1.100 -server-port 8000")
	fmt.Println("  ./subtitle-client upload audio.mp3")
	fmt.Println("  ./subtitle-client upload audio.mp3 -lang en")
	fmt.Println()
	fmt.Println("支持的语言代码: zh, en, ja, ko, fr, de, es, ru, it, pt 等")
}

// ================= 实时流模式 =================

func runStreamMode(lang string) {
	fmt.Println("🚀 实时字幕监听模式启动...")
	fmt.Printf("🔗 服务端: %s\n", ServerURL)
	if lang != "" {
		fmt.Printf("🌐 强制语言: %s\n", lang)
	}

	// 启动本地 WS 服务器（供 Chrome 插件连接）
	localAddr := fmt.Sprintf("%s:%d", globalConfig.Local.Host, globalConfig.Local.Port)
	localServer := NewLocalServer(localAddr)
	go localServer.Start()
	fmt.Printf("🔌 本地服务: http://localhost:%d/stream\n", globalConfig.Local.Port)

	// 1. 初始化音频系统
	if err := portaudio.Initialize(); err != nil {
		log.Fatalf("❌ 音频初始化失败: %v", err)
	}
	defer portaudio.Terminate()

	// 2. 寻找最佳设备
	device, err := findBestDevice()
	if err != nil {
		fmt.Println("\n⚠️ 未找到理想的音频设备，尝试使用默认输入设备")
		device, err = findDefaultDevice()
		if err != nil {
			log.Fatalf("❌ 找不到音频设备: %v\n\n💡 提示: 运行 './subtitle-client devices' 查看可用设备", err)
		}
	}
	fmt.Printf("✅ 使用设备: %s\n", device.Name)

	wsURL := ServerURL
	if lang != "" {
		wsURL = fmt.Sprintf("%s?lang=%s", ServerURL, lang)
	}

	// 等待退出信号
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	// 外循环：重连
	for {
		fmt.Println("🔄 正在连接服务端...")
		ctx, cancel := context.WithCancel(context.Background())
		ws := connectWithRetry(ctx, wsURL, 3)
		if ws == nil {
			fmt.Println("⚠️ 无法连接服务端，5 秒后重试...")
			select {
			case <-time.After(5 * time.Second):
				cancel()
				continue
			case <-sig:
				fmt.Println("\n\n🛑 退出中...")
				cancel()
				return
			}
		}

		// 音频回调用的 stream
		streamParams := portaudio.StreamParameters{
			Input: portaudio.StreamDeviceParameters{
				Device:   device,
				Channels: globalConfig.Audio.Channels,
				Latency:  device.DefaultLowInputLatency,
			},
			SampleRate:      float64(globalConfig.Audio.SampleRate),
			FramesPerBuffer: globalConfig.Audio.BufferSize,
		}

		// 用 recvDone 通知音频流停止
		recvDone := make(chan struct{})
		var stream *portaudio.Stream

		stream, err = portaudio.OpenStream(streamParams, func(in []int16) {
			// 连接已断开时不再发送
			select {
			case <-recvDone:
				return
			default:
			}

			byteBuffer := make([]byte, len(in)*2)
			for i, v := range in {
				byteBuffer[i*2] = byte(v)
				byteBuffer[i*2+1] = byte(v >> 8)
			}
			ws.Write(ctx, websocket.MessageBinary, byteBuffer)
		})
		if err != nil {
			log.Fatalf("❌ 打开流失败: %v", err)
		}

		if err := stream.Start(); err != nil {
			log.Fatalf("❌ 启动流失败: %v", err)
		}
		fmt.Println("🎙️ 正在监听系统声音... (Ctrl+C 停止)")
		fmt.Println("─────────────────────────────────────────")

		// 接收消息协程
		disconnected := make(chan struct{})
		go func() {
			for {
				var r Response
				if err := wsjson.Read(ctx, ws, &r); err != nil {
					closeStatus := websocket.CloseStatus(err)
					if closeStatus == websocket.StatusNormalClosure ||
						closeStatus == websocket.StatusGoingAway {
						fmt.Println("🔌 服务端已断开")
					} else {
						fmt.Printf("⚠️ WebSocket 连接断开: %v\n", err)
					}
					// 通知音频流停止
					close(recvDone)
					ws.Close(websocket.StatusNormalClosure, "")
					cancel()
					close(disconnected)
					return
				}
				// 终端输出
				fmt.Printf("\r\x1b[K🇨🇳 %s", r.Translated)
				if r.Original != r.Translated && r.Original != "" {
					fmt.Printf("\n   🎤 %s\n", r.Original)
				}
				// 广播给 Chrome 插件
				localServer.Broadcast(r)
			}
		}()

		// 等待断开或退出
		select {
		case <-disconnected:
			// WebSocket 断开，清理后重连
			fmt.Println("🔄 连接断开，准备重连...")
			stream.Stop()
			stream.Close()
			time.Sleep(2 * time.Second)
			continue
		case <-sig:
			// Ctrl+C，退出
			fmt.Println("\n\n🛑 退出中...")
			stream.Stop()
			stream.Close()
			ws.Close(websocket.StatusNormalClosure, "")
			cancel()
			return
		}
	}
}

// 带重试的 WebSocket 连接
func connectWithRetry(ctx context.Context, url string, maxRetries int) *websocket.Conn {
	for attempt := 1; attempt <= maxRetries; attempt++ {
		ws, _, err := websocket.Dial(ctx, url, nil)
		if err == nil {
			fmt.Println("✅ 已连接服务器")
			return ws
		}
		fmt.Printf("⚠️ 连接失败 (%d/%d): %v\n", attempt, maxRetries, err)
		if attempt < maxRetries {
			time.Sleep(2 * time.Second)
		}
	}
	return nil
}

// ================= 文件上传模式 =================

func runUploadMode(filePath string, lang string) {
	fmt.Printf("📤 上传模式: %s\n", filePath)
	if lang != "" {
		fmt.Printf("🌐 强制语言: %s\n", lang)
	}

	// 1. 检查文件是否存在
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		log.Fatalf("❌ 文件不存在: %s", filePath)
	}

	// 2. 获取文件大小
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		log.Fatalf("❌ 读取文件信息失败: %v", err)
	}
	fileSize := fileInfo.Size()

	if fileSize == 0 {
		log.Fatalf("❌ 文件为空")
	}

	fmt.Printf("📦 文件大小: %.2f MB\n", float64(fileSize)/(1024*1024))
	fmt.Println("⏳ 正在上传并翻译...")

	// 3. 一次性读取到内存构建 multipart 请求
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)

	fileData, err := os.ReadFile(filePath)
	if err != nil {
		log.Fatalf("❌ 读取文件失败: %v", err)
	}

	part, err := w.CreateFormFile("file", filepath.Base(filePath))
	if err != nil {
		log.Fatalf("❌ 创建表单失败: %v", err)
	}

	part.Write(fileData)
	
	// 添加语言参数
	if lang != "" {
		w.WriteField("language", lang)
	}
	
	w.Close()

	fmt.Printf("📦 请求大小: %.2f MB\n", float64(body.Len())/(1024*1024))

	// 4. 创建请求
	httpTimeout, _ := time.ParseDuration(globalConfig.Timeout.HTTP)
	client := &http.Client{Timeout: httpTimeout}
	req, err := http.NewRequest("POST", UploadURL, body)
	if err != nil {
		log.Fatalf("❌ 创建请求失败: %v", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	// 5. 发送请求
	fmt.Print("📤 上传中")
	resp, err := sendWithAnimation(client, req)
	if err != nil {
		log.Fatalf("❌ 请求失败: %v\n\n💡 提示: 请确保服务端运行在 %s", err, UploadURL)
	}
	defer resp.Body.Close()

	// 7. 解析响应
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Fatalf("❌ 读取响应失败: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		log.Fatalf("❌ 服务器错误 (%d): %s", resp.StatusCode, string(respBody))
	}

	var result UploadResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		log.Fatalf("❌ 解析响应失败: %v", err)
	}

	// 8. 显示结果
	fmt.Println("\n═══════════════════════════════════════════")
	fmt.Println("✅ 翻译完成")
	fmt.Println("═══════════════════════════════════════════")

	// 优先使用新格式（带 segments）
	if len(result.Segments) > 0 {
		fmt.Printf("📊 音频时长: %.1fs | 片段数: %d | 耗时: %.1fs\n",
			result.Info.Duration, result.Info.SegmentsCount, result.Info.ElapsedSeconds)
		fmt.Println()
		
		// 逐段显示
		for _, seg := range result.Segments {
			fmt.Printf("[%s → %s] 🎤 %s\n", 
				formatTimestamp(seg.Start), 
				formatTimestamp(seg.End),
				seg.Original)
			fmt.Printf("               🇨🇳 %s\n\n", seg.Translated)
		}
	} else if result.Original != "" {
		// 兼容旧格式
		fmt.Printf("\n🎤 原文:\n%s\n", result.Original)
		if result.Translated != "" {
			fmt.Printf("\n🇨🇳 译文:\n%s\n", result.Translated)
		}
	}

	fmt.Println("═══════════════════════════════════════════")

	// 9. 保存为 SRT 文件
	srtPath := strings.TrimSuffix(filePath, filepath.Ext(filePath)) + ".srt"
	if result.SRT != "" {
		// 新格式：直接使用服务端生成的 SRT
		if err := os.WriteFile(srtPath, []byte(result.SRT), 0644); err == nil {
			fmt.Printf("\n💾 字幕已保存: %s\n", srtPath)
		}
	} else if result.Translated != "" {
		// 兼容旧格式
		if err := saveAsSRT(srtPath, result.Original, result.Translated); err == nil {
			fmt.Printf("\n💾 字幕已保存: %s\n", srtPath)
		}
	}
}

// 发送请求时显示动画
func sendWithAnimation(client *http.Client, req *http.Request) (*http.Response, error) {
	done := make(chan bool)
	go func() {
		animation := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		i := 0
		for {
			select {
			case <-done:
				return
			default:
				fmt.Printf("\r📤 上传中 %s", animation[i%len(animation)])
				i++
				time.Sleep(100 * time.Millisecond)
			}
		}
	}()

	resp, err := client.Do(req)
	done <- true
	fmt.Println()
	return resp, err
}

// 格式化时间戳 (秒 → 00:00:01,234)
func formatTimestamp(seconds float64) string {
	hours := int(seconds) / 3600
	minutes := (int(seconds) % 3600) / 60
	secs := int(seconds) % 60
	millis := int((seconds - float64(int(seconds))) * 1000)
	return fmt.Sprintf("%02d:%02d:%02d,%03d", hours, minutes, secs, millis)
}

// 简易 SRT 保存（单段字幕）
func saveAsSRT(path, original, translated string) error {
	content := "1\n00:00:00,000 --> 00:00:30,000\n" + translated + "\n\n"
	return os.WriteFile(path, []byte(content), 0644)
}

// ================= 设备管理 =================

func listDevices() {
	fmt.Println("🔊 可用音频输入设备:")
	fmt.Println("─────────────────────────────────────────")

	if err := portaudio.Initialize(); err != nil {
		log.Fatalf("❌ 音频初始化失败: %v", err)
	}
	defer portaudio.Terminate()

	devices, err := portaudio.Devices()
	if err != nil {
		log.Fatalf("❌ 获取设备列表失败: %v", err)
	}

	if len(devices) == 0 {
		fmt.Println("⚠️ 未找到任何音频设备")
		return
	}

	for _, info := range devices {
		if info.MaxInputChannels == 0 {
			continue
		}

		marker := "  "
		defaultDev, _ := portaudio.DefaultInputDevice()
		if defaultDev != nil && info.Index == defaultDev.Index {
			marker = "⭐"
		}

		// 检测设备类型
		devType := detectDeviceType(info.Name)

		fmt.Printf("%s [%d] %s\n", marker, info.Index, info.Name)
		fmt.Printf("   类型: %s | 声道: %d | 采样率: %.0f Hz\n",
			devType, info.MaxInputChannels, info.DefaultSampleRate)
		fmt.Println()
	}

	fmt.Println("─────────────────────────────────────────")
	fmt.Println("💡 推荐: 选择标注为 '系统内录/虚拟设备' 的设备进行实时监听")
	fmt.Println("   如果没有，请先安装 BlackHole: brew install blackhole-2ch")
}

func detectDeviceType(name string) string {
	nameLower := strings.ToLower(name)

	if strings.Contains(nameLower, "blackhole") ||
		strings.Contains(nameLower, "loopback") {
		return "🎯 系统内录 (推荐)"
	}
	if strings.Contains(nameLower, "monitor") ||
		strings.Contains(nameLower, "stereo mix") ||
		strings.Contains(nameLower, "what u hear") {
		return "🎯 系统内录"
	}
	if strings.Contains(nameLower, "mic") ||
		strings.Contains(nameLower, "microphone") ||
		strings.Contains(nameLower, "内置麦克风") {
		return "🎤 麦克风"
	}
	if strings.Contains(nameLower, "input") ||
		strings.Contains(nameLower, "line in") {
		return "🔌 线路输入"
	}
	return "📻 其他"
}

// ================= 设备查找 =================

func findBestDevice() (*portaudio.DeviceInfo, error) {
	devices, err := portaudio.Devices()
	if err != nil {
		return nil, err
	}

	for _, info := range devices {
		if info.MaxInputChannels == 0 {
			continue
		}

		name := strings.ToLower(info.Name)
		// 优先选择虚拟音频设备（系统内录）
		if strings.Contains(name, "blackhole") ||
			strings.Contains(name, "loopback") ||
			strings.Contains(name, "monitor") ||
			strings.Contains(name, "stereo mix") ||
			strings.Contains(name, "cable") {
			return info, nil
		}
	}

	return nil, fmt.Errorf("未找到虚拟音频设备")
}

func findDefaultDevice() (*portaudio.DeviceInfo, error) {
	return portaudio.DefaultInputDevice()
}

// ================= 本地 HTTP SSE 服务器 =================

type LocalServer struct {
	addr        string
	mu          sync.Mutex
	pollClients map[chan string]bool
}

func NewLocalServer(addr string) *LocalServer {
	return &LocalServer{
		addr:        addr,
		pollClients: make(map[chan string]bool),
	}
}

func (s *LocalServer) Start() {
	http.HandleFunc("/stream", s.handleStream)
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Content-Type", "application/json")
		s.mu.Lock()
		count := len(s.pollClients)
		s.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]interface{}{
			"status":  "ok",
			"clients": count,
		})
	})
	fmt.Printf("📡 本地服务启动在 http://%s/stream\n", s.addr)
	if err := http.ListenAndServe(s.addr, nil); err != nil {
		fmt.Printf("⚠️ 本地服务器错误: %v\n", err)
	}
}

// 处理 SSE 流式请求
func (s *LocalServer) handleStream(w http.ResponseWriter, r *http.Request) {
	// 设置 SSE 头
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// 处理 OPTIONS 预检请求
	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusOK)
		return
	}

	// 创建一个频道供此请求使用（缓冲 10 条消息）
	ch := make(chan string, 10)
	s.mu.Lock()
	s.pollClients[ch] = true
	count := len(s.pollClients)
	s.mu.Unlock()

	fmt.Printf("🔗 插件已连接 (SSE), 当前 %d 个客户端\n", count)

	defer func() {
		s.mu.Lock()
		delete(s.pollClients, ch)
		s.mu.Unlock()
		fmt.Println("🔌 插件已断开 (SSE)")
	}()

	// 发送连接成功标记
	fmt.Fprintf(w, "data: %s\n\n", `{"connected":true}`)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	// 循环：持续推送数据
	for {
		select {
		case data := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", data)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		case <-time.After(15 * time.Second):
			// 心跳包
			fmt.Fprintf(w, ": heartbeat\n\n")
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		case <-r.Context().Done():
			return
		}
	}
}

func (s *LocalServer) Broadcast(data Response) {
	msg, _ := json.Marshal(data)
	s.mu.Lock()
	defer s.mu.Unlock()

	// 调试日志：查看广播内容
	fmt.Printf("📡 广播字幕: %s\n", string(msg))

	for ch := range s.pollClients {
		select {
		case ch <- string(msg):
		default:
			// 客户端太慢，跳过
		}
	}
}
