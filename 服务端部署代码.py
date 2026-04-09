import io
import wave
import subprocess
import json
import asyncio
import numpy as np
import httpx
import time
import gc
import threading
import psutil
import os
import re
from typing import Optional, List, Dict
from fastapi import FastAPI, UploadFile, File, WebSocket, WebSocketDisconnect, HTTPException
from faster_whisper import WhisperModel

app = FastAPI(title="Real-time AI Subtitle Server")

# ================= 配置中心 =================
# 实时流：small 模型（快速低延迟，约 0.5 倍实时）
STREAM_MODEL_NAME = "small"
# 文件上传：large-v3-turbo 模型（高精度，CPU 32核可接受）
UPLOAD_MODEL_NAME = "large-v3-turbo"

DEVICE = "cpu"  # 如有 NVIDIA 显卡改为 "cuda"
COMPUTE_TYPE = "int8"  # CPU: int8, GPU: float16

LLM_API_URL = "http://192.168.3.55:8080/v1/chat/completions"
LLM_API_KEY = "local"
LLM_MODEL = "gpt"

# 内存管理配置
MAX_FILE_SIZE = 500 * 1024 * 1024  # 文件上传最大 500MB
MAX_CONCURRENT_UPLOADS = 2           # 最多同时处理 2 个上传
WS_MAX_BUFFER_SECONDS = 8           # WebSocket 最大缓冲 8 秒
MEMORY_CHECK_INTERVAL = 10          # 每 N 次请求检查一次内存
MEMORY_LIMIT_GB = 10                # 内存上限 10GB（总内存 128GB 的 ~8%）
MODEL_IDLE_TIMEOUT = 1800           # 模型 30 分钟未使用自动卸载
# ===========================================


# ================= 内存管理 =================

class MemoryManager:
    """内存管理器"""
    
    def __init__(self, limit_gb: float = MEMORY_LIMIT_GB):
        self.limit_bytes = int(limit_gb * 1024 ** 3)
        self.request_count = 0
        self.lock = threading.Lock()
    
    def track_request(self):
        """记录请求并检查内存"""
        with self.lock:
            self.request_count += 1
            
            if self.request_count % MEMORY_CHECK_INTERVAL == 0:
                return self.check_and_cleanup()
        return None
    
    def check_and_cleanup(self) -> Optional[str]:
        """检查内存使用，必要时触发 GC"""
        process = psutil.Process(os.getpid())
        mem = process.memory_info()
        mem_mb = mem.rss / 1024 / 1024
        
        info = f"💾 内存: {mem_mb:.0f}MB / {self.limit_bytes / 1024 / 1024:.0f}MB"
        
        if mem.rss > self.limit_bytes:
            print(f"⚠️ {info} - 超过限制，触发 GC...")
            gc.collect()
            
            mem_after = process.memory_info()
            mem_after_mb = mem_after.rss / 1024 / 1024
            return f"{info} → GC后: {mem_after_mb:.0f}MB"
        
        print(info)
        return info


memory_manager = MemoryManager()


def force_release(*args):
    """强制释放变量（辅助函数）"""
    for var in args:
        try:
            del var
        except:
            pass
    gc.collect()


upload_semaphore = threading.Semaphore(MAX_CONCURRENT_UPLOADS)


# ================= 模型缓存管理 =================

class ModelCache:
    """
    模型懒加载 + 缓存管理
    
    - 按需加载，不预加载
    - 记录最后使用时间
    - 支持手动/自动卸载
    """
    
    def __init__(self):
        self._models: Dict[str, WhisperModel] = {}
        self._last_used: Dict[str, float] = {}
        self._lock = threading.Lock()
        self._loading: Dict[str, threading.Lock] = {}
    
    def get(self, name: str) -> WhisperModel:
        """获取模型（懒加载）"""
        with self._lock:
            if name not in self._models:
                self._load(name)
            self._last_used[name] = time.time()
            return self._models[name]
    
    def _load(self, name: str):
        """加载模型（带锁，防止并发重复加载）"""
        if name not in self._loading:
            self._loading[name] = threading.Lock()
        
        with self._loading[name]:
            # 双重检查
            if name in self._models:
                return
            
            print(f"🔄 正在加载模型: {name} ...")
            start = time.time()
            
            self._models[name] = WhisperModel(
                name, device=DEVICE, compute_type=COMPUTE_TYPE
            )
            
            elapsed = time.time() - start
            self._last_used[name] = time.time()
            
            mem = psutil.Process(os.getpid()).memory_info().rss / 1024 / 1024
            print(f"✅ {name} 加载完成 ({elapsed:.1f}s), 当前内存: {mem:.0f}MB")
    
    def unload(self, name: str) -> bool:
        """卸载指定模型"""
        with self._lock:
            if name in self._models:
                del self._models[name]
                del self._last_used[name]
                gc.collect()
                
                mem = psutil.Process(os.getpid()).memory_info().rss / 1024 / 1024
                print(f"🗑️ 已卸载模型: {name}, 当前内存: {mem:.0f}MB")
                return True
            return False
    
    def unload_idle(self, timeout: float = MODEL_IDLE_TIMEOUT) -> List[str]:
        """卸载长时间未使用的模型"""
        now = time.time()
        unloaded = []
        
        with self._lock:
            for name in list(self._last_used.keys()):
                if now - self._last_used[name] > timeout:
                    if self.unload(name):
                        unloaded.append(name)
        
        return unloaded
    
    def status(self) -> Dict:
        """返回模型缓存状态"""
        with self._lock:
            return {
                name: {
                    "loaded": True,
                    "last_used": self._last_used[name],
                    "idle_seconds": round(time.time() - self._last_used[name], 0)
                }
                for name in self._models
            }


model_cache = ModelCache()

# HTTP 客户端（必须在翻译函数之前初始化）
http_client = httpx.AsyncClient(timeout=60.0)  # LLM 可能较慢，给足超时

# LLM 串行锁：确保同一时间只有一个翻译请求
llm_lock = asyncio.Lock()


# ================= 工具函数 =================

def pcm_bytes_to_float32(pcm_bytes: bytes) -> np.ndarray:
    """int16 PCM → float32 numpy 数组 (归一化到 [-1, 1])"""
    int16_data = np.frombuffer(pcm_bytes, dtype=np.int16)
    return int16_data.astype(np.float32) / 32768.0


def format_timestamp(seconds: float) -> str:
    """秒 → SRT 时间戳格式 (00:00:01,234)"""
    hours = int(seconds // 3600)
    minutes = int((seconds % 3600) // 60)
    secs = int(seconds % 60)
    millis = int((seconds % 1) * 1000)
    return f"{hours:02d}:{minutes:02d}:{secs:02d},{millis:03d}"


def segments_to_srt(segments: List[Dict]) -> str:
    """将 segments 列表转换为 SRT 格式文本
    格式：翻译在上，原文在下
    """
    lines = []
    for i, seg in enumerate(segments, 1):
        start = format_timestamp(seg["start"])
        end = format_timestamp(seg["end"])
        translated = seg.get("translated", "")
        original = seg.get("original", "")
        
        # 翻译在上，原文在下
        if translated:
            text = f"{translated}\n{original}"
        else:
            text = original
        
        lines.append(f"{i}\n{start} --> {end}\n{text}\n")
    return "\n".join(lines)


def process_audio_to_pcm(audio_bytes: bytes) -> bytes:
    """使用 ffmpeg 在内存中将任意音频转为 16kHz/16bit/mono PCM"""
    cmd = [
        "ffmpeg", "-i", "pipe:0",
        "-f", "s16le", "-acodec", "pcm_s16le",
        "-ar", "16000", "-ac", "1",
        "pipe:1"
    ]
    proc = subprocess.Popen(
        cmd,
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE
    )
    pcm_data, stderr_data = proc.communicate(input=audio_bytes)
    if proc.returncode != 0:
        err_msg = stderr_data.decode('utf-8', errors='ignore')
        print(f"❌ FFmpeg 错误: {err_msg}")
        raise ValueError(f"FFmpeg 转换失败: {err_msg[:300]}")
    if len(pcm_data) == 0:
        raise ValueError("FFmpeg 输出为空，可能是不支持的音频格式")
    return pcm_data


# ================= 翻译功能 =================

# 语言代码 → 中文名称映射
LANG_NAMES = {
    "ja": "日语", "en": "英语", "zh": "中文", "ko": "韩语",
    "fr": "法语", "de": "德语", "es": "西班牙语", "ru": "俄语",
    "it": "意大利语", "pt": "葡萄牙语", "nl": "荷兰语", "ar": "阿拉伯语",
    "th": "泰语", "vi": "越南语", "id": "印尼语", "tr": "土耳其语",
    "pl": "波兰语", "uk": "乌克兰语",
}


def _build_translation_prompt(source_lang_code: str) -> str:
    """根据源语言代码构建翻译提示词"""
    lang_name = LANG_NAMES.get(source_lang_code, source_lang_code)
    return (
        f"你是翻译助手。将输入的{lang_name}文本逐行翻译为流畅简体中文。\n"
        "注意：即使输入包含汉字，也请按源语言语法理解。\n"
        "严格要求：\n"
        "1. 每行输出一条译文，纯文本\n"
        "2. 绝对不要输出任何序号、方括号、编号\n"
        "3. 绝对不要解释\n"
        "4. 行数必须与输入完全一致"
    )


async def translate_single_text(text: str, source_lang: str = "") -> str:
    """翻译单段文本（动态语言检测，串行不并发）"""
    if not text.strip():
        return ""
    
    lang_name = LANG_NAMES.get(source_lang, "")
    system_content = (
        f"你是翻译助手。将输入的{lang_name}文本翻译为流畅简体中文。"
        "直接输出译文，无多余解释。"
    ) if lang_name else "你是翻译助手。将输入文本翻译为流畅简体中文。直接输出译文。"
    
    async with llm_lock:
        payload = {
            "model": LLM_MODEL,
            "messages": [
                {"role": "system", "content": system_content},
                {"role": "user", "content": text}
            ],
            "temperature": 0.3,
            "max_tokens": 200
        }
        try:
            resp = await http_client.post(
                LLM_API_URL,
                json=payload,
                headers={"Authorization": f"Bearer {LLM_API_KEY}"}
            )
            resp.raise_for_status()
            data = resp.json()
            result = data["choices"][0]["message"]["content"].strip()
            
            # 诊断：翻译结果和原文相同
            if result == text:
                print(f"⚠️ LLM 返回原文（未翻译）: {text[:30]}...")
            
            return result
        except Exception as e:
            print(f"❌ LLM 调用失败: {e}")
            return text


async def translate_batch(texts: List[str], source_lang: str = "") -> List[str]:
    """
    批量翻译：将所有原文合并为一次 LLM 请求（动态语言检测）
    减少 HTTP往返次数，大幅降低延迟
    """
    if not texts:
        return []
    
    combined = "\n".join(f"[{i+1}] {t}" for i, t in enumerate(texts))
    system_prompt = _build_translation_prompt(source_lang)
    
    payload = {
        "model": LLM_MODEL,
        "messages": [
            {"role": "system", "content": system_prompt},
            {"role": "user", "content": combined}
        ],
        "temperature": 0.3,
        "max_tokens": 2000
    }
    
    try:
        async with llm_lock:
            resp = await http_client.post(
                LLM_API_URL,
                json=payload,
                headers={"Authorization": f"Bearer {LLM_API_KEY}"}
            )
            resp.raise_for_status()
            data = resp.json()
            translated = data["choices"][0]["message"]["content"].strip()
        
        # 诊断：打印 LLM 原始返回
        print(f"📝 LLM 原始返回（前100字）: {translated[:100]}...")
        
        # 清洗序号：去除 [1]、1.、① 等格式
        translated_lines = [
            re.sub(r'^[\[\(]?\d+[\]\)\.、\s]*', '', line.strip())
            for line in translated.split("\n")
            if line.strip()
        ]
        
        if len(translated_lines) != len(texts):
            print(f"⚠️ 批量翻译行数不匹配 ({len(translated_lines)} vs {len(texts)}), 回退到逐段翻译")
            results = []
            for t in texts:
                results.append(await translate_single_text(t, source_lang))
            return results
        
        return translated_lines
        
    except Exception as e:
        print(f"⚠️ 批量翻译失败: {e}, 回退到逐段翻译")
        results = []
        for t in texts:
            results.append(await translate_single_text(t, source_lang))
        return results


# ================= 识别核心 =================

async def run_transcription_with_segments(audio_array: np.ndarray, model: WhisperModel, language: str = None) -> tuple:
    """
    执行识别，返回带时间戳的 segments 和检测到的语言
    参数:
        language: 指定语言代码 (如 'zh', 'en', 'ja')，None 表示自动检测
    返回: (segments_list, detected_lang_name)
    """
    segments, info = model.transcribe(
        audio_array,
        language=language,  # None 时自动检测，否则使用指定语言
        vad_filter=True,
        vad_parameters=dict(
            min_silence_duration_ms=500,
        )
    )

    detected_lang = info.language
    lang_name = LANG_NAMES.get(detected_lang, detected_lang)
    
    if language:
        print(f"🌐 强制使用语言: {lang_name} ({detected_lang})")
    else:
        print(f"📝 Whisper 检测到语言: {lang_name} ({detected_lang}, 置信度: {info.language_probability:.1f}%)")

    result = []
    for seg in segments:
        result.append({
            "start": seg.start,
            "end": seg.end,
            "original": seg.text.strip()
        })

    if result:
        print(f"📝 第1段原文: {result[0]['original'][:50]}...")

    return result, detected_lang


async def translate_segments(segments: List[Dict], source_lang: str = "") -> List[Dict]:
    """
    为 segments 添加 translated 字段（批量翻译，动态语言检测）
    注意：不修改原 segments，返回新的列表
    """
    if not segments:
        return segments

    # 如果检测到的语言已经是中文，直接返回
    if source_lang == "zh":
        print("📝 识别结果为中文，跳过翻译")
        for seg in segments:
            seg["translated"] = seg["original"]
        return segments

    # 阶段1：提取原文（只读，不碰原数据）
    originals = [seg["original"] for seg in segments]
    lang_name = LANG_NAMES.get(source_lang, source_lang)
    print(f"🌐 开始批量翻译 {len(originals)} 段 ({lang_name} → 中文)...")
    start = time.time()

    translated_list = await translate_batch(originals, source_lang)

    elapsed = time.time() - start
    print(f"✅ 翻译完成 ({elapsed:.1f}s)")

    # 阶段2：构建新的 segments 列表（保留原文 + 添加翻译）
    result_segments = []
    for i, seg in enumerate(segments):
        translated_text = translated_list[i] if i < len(translated_list) else seg["original"]
        
        result_segments.append({
            "start": seg["start"],
            "end": seg["end"],
            "original": seg["original"],      # 保持原文不变
            "translated": translated_text     # 新字段：翻译
        })

    return result_segments


# ================= 健康检查 =================

@app.get("/health")
async def health_check():
    process = psutil.Process(os.getpid())
    mem = process.memory_info()
    return {
        "status": "ok",
        "stream_model": STREAM_MODEL_NAME,
        "upload_model": UPLOAD_MODEL_NAME,
        "device": DEVICE,
        "memory_mb": round(mem.rss / 1024 / 1024, 0),
        "max_uploads": MAX_CONCURRENT_UPLOADS,
        "loaded_models": model_cache.status(),
    }


# ================= 模型管理接口 =================

@app.post("/models/{name}/unload")
async def unload_model(name: str):
    """手动卸载模型"""
    if model_cache.unload(name):
        return {"status": "ok", "message": f"已卸载 {name}"}
    return {"status": "not_found", "message": f"模型 {name} 未加载"}


@app.post("/models/unload_idle")
async def unload_idle_models():
    """卸载长时间未使用的模型"""
    unloaded = model_cache.unload_idle()
    return {
        "status": "ok",
        "unloaded": unloaded,
        "count": len(unloaded)
    }


@app.get("/models/status")
async def models_status():
    """查看模型加载状态"""
    return model_cache.status()


# ================= 1. HTTP 接口：文件上传 =================

@app.post("/transcribe-file")
async def transcribe_file(file: UploadFile = File(...), language: str = None):
    """
    文件上传转录接口
    参数:
        file: 音频文件
        language: 可选，强制指定语言代码 (如 'zh', 'en', 'ja')
    """
    memory_manager.track_request()

    if not upload_semaphore.acquire(timeout=0):
        raise HTTPException(429, "服务器繁忙，请稍后重试")

    total_start = time.time()

    content = None
    pcm_data = None
    audio_array = None

    try:
        content = await file.read()

        if len(content) > MAX_FILE_SIZE:
            raise HTTPException(400, f"文件过大 (最大 {MAX_FILE_SIZE // 1024 // 1024}MB)")

        if not content:
            raise HTTPException(400, "Empty file")

        print(f"\n{'='*50}")
        print(f"📥 文件上传: {file.filename}, {len(content)} bytes")
        if language:
            print(f"🌐 强制语言: {language}")
        else:
            print("🌐 自动语言检测")

        # 懒加载上传模型
        model = model_cache.get(UPLOAD_MODEL_NAME)
        segments = None

        try:
            pcm_start = time.time()
            pcm_data = process_audio_to_pcm(content)
            print(f"✅ FFmpeg 完成: {len(pcm_data)} bytes ({time.time()-pcm_start:.1f}s)")

            audio_array = pcm_bytes_to_float32(pcm_data)
            duration = len(audio_array) / 16000
            print(f"✅ 音频时长: {duration:.1f}s, numpy shape={audio_array.shape}")

            print(f"🎤 开始识别 (模型: {UPLOAD_MODEL_NAME})...")
            recog_start = time.time()
            segments, detected_lang = await run_transcription_with_segments(audio_array, model, language)
            print(f"✅ 识别完成: {len(segments)} 段 ({time.time()-recog_start:.1f}s)")

            if not segments:
                return {
                    "status": "success",
                    "segments": [],
                    "srt": "",
                    "info": {"duration": duration, "segments_count": 0}
                }

            segments = await translate_segments(segments, detected_lang)
            srt_text = segments_to_srt(segments)

            total_elapsed = time.time() - total_start
            print(f"✅ 全部完成: {total_elapsed:.1f}s")
            print(f"{'='*50}\n")

            return {
                "status": "success",
                "segments": segments,
                "srt": srt_text,
                "info": {
                    "duration": round(duration, 1),
                    "segments_count": len(segments),
                    "elapsed_seconds": round(total_elapsed, 1)
                }
            }

        finally:
            force_release(content, pcm_data, audio_array)

    except ValueError as e:
        print(f"❌ 音频处理错误: {e}")
        raise HTTPException(400, str(e))
    except HTTPException:
        raise
    except Exception as e:
        print(f"❌ File Process Error: {e}")
        import traceback
        traceback.print_exc()
        raise HTTPException(500, str(e))
    finally:
        upload_semaphore.release()


# ================= 2. WebSocket 接口：实时流 =================

@app.websocket("/ws/stream")
async def websocket_stream(ws: WebSocket):
    await ws.accept()

    # 从 URL query 参数读取语言设置
    from urllib.parse import parse_qs, urlparse
    
    # 获取查询参数
    query_string = ws.url.query if hasattr(ws.url, 'query') else ""
    query_params = parse_qs(query_string)
    forced_lang = query_params.get("lang", [None])[0]  # None 或指定语言
    
    # 懒加载流模型
    model = model_cache.get(STREAM_MODEL_NAME)

    max_buffer_bytes = 16000 * 2 * WS_MAX_BUFFER_SECONDS
    buffer = bytearray()

    min_threshold = 16000 * 2 * 2
    max_threshold = 16000 * 2 * 6
    overlap_seconds = 3.0
    overlap_bytes = int(16000 * 2 * overlap_seconds)

    print("🔗 新的实时流连接")
    if forced_lang:
        print(f"🌐 强制语言模式: {forced_lang}")
    else:
        print("🌐 自动语言检测模式")
    
    segment_counter = 0

    try:
        while True:
            try:
                data = await ws.receive_bytes()
            except Exception as e:
                print(f"🔌 接收数据失败（客户端可能已断开）: {e}")
                break

            buffer.extend(data)

            if len(buffer) > max_buffer_bytes:
                excess = len(buffer) - max_buffer_bytes
                buffer = buffer[excess:]
                print(f"⚠️ 缓冲区溢出，丢弃 {excess} bytes")

            current_threshold = min(max_threshold, min_threshold + len(buffer) // 4)

            if len(buffer) >= current_threshold:
                try:
                    overlap_data = buffer[-overlap_bytes:] if len(buffer) > overlap_bytes else b""

                    audio_array = np.frombuffer(bytes(buffer), dtype=np.int16).astype(np.float32) / 32768.0

                    segs, info = model.transcribe(
                        audio_array,
                        language=forced_lang,  # 使用强制语言或 None（自动检测）
                        vad_filter=True,
                        beam_size=5,
                        condition_on_previous_text=True,
                    )

                    raw_text = " ".join(seg.text.strip() for seg in segs)
                    detected_lang = info.language

                    if raw_text.strip():
                        segment_counter += 1
                        trans_text = await translate_single_text(raw_text, detected_lang)

                        try:
                            await ws.send_json({
                                "original": raw_text,
                                "translated": trans_text,
                                "index": segment_counter
                            })
                            print(f"📝 [{segment_counter}] {raw_text[:30]}... → {trans_text[:30]}...")
                        except Exception as send_err:
                            print(f"⚠️ 发送失败（客户端可能已断开）: {send_err}")
                            break

                    del audio_array

                except Exception as e:
                    import traceback
                    print(f"⚠️ 识别错误: {e}")
                    traceback.print_exc()
                    # 不清空 buffer，下次继续

                buffer.clear()
                if overlap_data:
                    buffer.extend(overlap_data)

    except WebSocketDisconnect:
        print("🔌 客户端断开")
    except Exception as e:
        import traceback
        print(f"❌ WS Error: {e}")
        traceback.print_exc()
    # 注意：不关闭 http_client，它是全局单例，其他连接还需要使用


# ================= 内存监控中间件 =================

@app.middleware("http")
async def memory_monitor(request, call_next):
    response = await call_next(request)
    memory_manager.track_request()
    return response


# ================= 启动信息 =================

print("=" * 50)
print("🚀 字幕服务启动完成")
print(f"   实时流模型: {STREAM_MODEL_NAME} (懒加载)")
print(f"   上传模型:   {UPLOAD_MODEL_NAME} (懒加载)")
print(f"   设备:       {DEVICE}")
print(f"   内存限制:   {MEMORY_LIMIT_GB}GB")
print("=" * 50)
print("💡 首次请求时会加载模型，可能需要 10-30 秒")
print("=" * 50)


if __name__ == "__main__":
    import uvicorn
    uvicorn.run(app, host="0.0.0.0", port=8000)