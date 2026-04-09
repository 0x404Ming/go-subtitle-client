#!/bin/bash

# ============================================================
# macOS 系统内录音频配置脚本
# 用于安装和配置 BlackHole 虚拟音频设备，实现系统声音监听
# ============================================================

set -e

echo "🎵 macOS 系统内录音频配置工具"
echo "============================================================"

# 检查 Homebrew
check_homebrew() {
    if ! command -v brew &> /dev/null; then
        echo "❌ 未检测到 Homebrew"
        echo ""
        echo "请先安装 Homebrew:"
        echo '  /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"'
        echo ""
        exit 1
    fi
    echo "✅ Homebrew 已安装"
}

# 检查 BlackHole 是否已安装
check_blackhole() {
    if brew list blackhole-2ch &> /dev/null; then
        echo "✅ BlackHole 2ch 已安装"
        return 0
    fi
    return 1
}

# 安装 BlackHole
install_blackhole() {
    echo ""
    echo "📦 正在安装 BlackHole 2ch..."
    echo "   (这是一个开源的虚拟音频设备，用于系统内录)"
    echo ""
    
    brew install blackhole-2ch
    
    echo ""
    echo "✅ BlackHole 安装完成"
}

# 配置多输出设备（关键步骤）
setup_multi_output() {
    echo ""
    echo "============================================================"
    echo "⚙️  配置多输出设备（让声音同时输出到扬声器 + BlackHole）"
    echo "============================================================"
    echo ""
    echo "请按以下步骤在 macOS 中配置:"
    echo ""
    echo "1. 打开「音频 MIDI 设置」:"
    echo "   - 按 Cmd+Space，输入「音频 MIDI 设置」或「Audio MIDI Setup」"
    echo "   - 或运行: open /Applications/Utilities/Audio\ MIDI\ Setup.app"
    echo ""
    echo "2. 创建多输出设备:"
    echo "   - 点击左下角 + 号 → 「创建多输出设备」"
    echo "   - 勾选以下两项:"
    echo "     ✓ BlackHole 2ch"
    echo "     ✓ 你的扬声器/内置扬声器 (Built-in Output)"
    echo "   - 将「BlackHole 2ch」设为主设备（右键 → 使用此设备进行漂移校正）"
    echo ""
    echo "3. 设置系统输出:"
    echo "   - 点击菜单栏音量图标 → 选择「多输出设备」"
    echo ""
    echo "💡 配置完成后，运行 './subtitle-client stream' 即可监听系统声音"
    echo ""
}

# 验证配置
verify_setup() {
    echo ""
    echo "============================================================"
    echo "🔍 验证配置..."
    echo "============================================================"
    echo ""
    
    # 检查是否有 BlackHole 设备
    if system_profiler SPAudioDataType | grep -i "blackhole" &> /dev/null; then
        echo "✅ BlackHole 设备已识别"
        echo ""
        echo "🎉 配置完成！"
        echo ""
        echo "下一步:"
        echo "  1. 确保系统音频输出设置为 BlackHole 或多输出设备"
        echo "  2. 运行: ./subtitle-client devices  (查看设备列表)"
        echo "  3. 运行: ./subtitle-client stream   (开始实时监听)"
        echo ""
    else
        echo "⚠️  未检测到 BlackHole 设备"
        echo ""
        echo "请尝试:"
        echo "  1. 重启电脑"
        echo "  2. 或手动加载: sudo kextload /Library/Extensions/BlackHole2ch_16ch.kext"
        echo ""
    fi
}

# 主流程
main() {
    check_homebrew
    
    if check_blackhole; then
        echo ""
        echo "BlackHole 已存在，跳过安装"
    else
        install_blackhole
    fi
    
    setup_multi_output
    verify_setup
    
    echo "============================================================"
    echo "📖 更多信息请查看 README.md"
    echo "============================================================"
}

# 运行
main
