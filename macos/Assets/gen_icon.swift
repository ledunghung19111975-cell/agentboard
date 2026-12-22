import Foundation
import CoreGraphics
import ImageIO
import Darwin

// 生成 1024×1024 应用图标：深色 Squircle 上的三列看板，右列高亮（暖琥珀橙圆点 + 对勾）。
// 用法：swiftc -O Assets/gen_icon.swift -o /tmp/gen_icon && /tmp/gen_icon Assets/AppIcon.png

let outPath = CommandLine.arguments.count > 1 ? CommandLine.arguments[1] : "AppIcon.png"
let size = 1024
let colorSpace = CGColorSpaceCreateDeviceRGB()
guard let ctx = CGContext(data: nil, width: size, height: size, bitsPerComponent: 8, bytesPerRow: 0,
                          space: colorSpace, bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else {
    fputs("无法创建绘图上下文\n", stderr)
    exit(1)
}

func rgb(_ hex: UInt32, _ alpha: CGFloat = 1) -> CGColor {
    CGColor(red: CGFloat((hex >> 16) & 0xFF) / 255.0,
            green: CGFloat((hex >> 8) & 0xFF) / 255.0,
            blue: CGFloat(hex & 0xFF) / 255.0,
            alpha: alpha)
}

func verticalGradient(_ top: CGColor, _ bottom: CGColor) -> CGGradient {
    CGGradient(colorsSpace: colorSpace, colors: [top, bottom] as CFArray, locations: [0, 1])!
}

// 1. 深色 Squircle 背景：#2C2C2E → #141416 垂直渐变 + 柔和白描边（0.12）。
let inset: CGFloat = 72
let squircle = CGRect(x: inset, y: inset, width: CGFloat(size) - inset * 2, height: CGFloat(size) - inset * 2)
let squirclePath = CGPath(roundedRect: squircle, cornerWidth: 180, cornerHeight: 180, transform: nil)

ctx.addPath(squirclePath)
ctx.clip()
ctx.drawLinearGradient(
    verticalGradient(rgb(0x2C2C2E), rgb(0x141416)),
    start: CGPoint(x: CGFloat(size) / 2, y: CGFloat(size)),
    end: CGPoint(x: CGFloat(size) / 2, y: 0),
    options: []
)
ctx.resetClip()

ctx.addPath(squirclePath)
ctx.setStrokeColor(rgb(0xFFFFFF, 0.12))
ctx.setLineWidth(6)
ctx.strokePath()

// 2. 三列圆角看板竖栏：自左向右白透明度递增（0.14 / 0.22 / 0.95）。
let columnWidth: CGFloat = 172
let columnGap: CGFloat = 64
let columnTop: CGFloat = 292
let columnHeight: CGFloat = 440
let columnRadius: CGFloat = 44
let columnY = CGFloat(size) - columnTop - columnHeight  // 顶部朝下的画布坐标转换
let firstX: CGFloat = (CGFloat(size) - columnWidth * 3 - columnGap * 2) / 2
let columnXs: [CGFloat] = [firstX, firstX + columnWidth + columnGap, firstX + (columnWidth + columnGap) * 2]
let columnAlphas: [CGFloat] = [0.14, 0.22, 0.95]

for (index, x) in columnXs.enumerated() {
    let rect = CGRect(x: x, y: columnY, width: columnWidth, height: columnHeight)
    ctx.addPath(CGPath(roundedRect: rect, cornerWidth: columnRadius, cornerHeight: columnRadius, transform: nil))
    ctx.setFillColor(rgb(0xFFFFFF, columnAlphas[index]))
    ctx.fillPath()
}

// 3. 左、中两列各画两条小卡片横条。
let barInset: CGFloat = 28
let barWidth = columnWidth - barInset * 2
let barHeight: CGFloat = 30
let barRadius: CGFloat = barHeight / 2
let barOffsets: [CGFloat] = [96, 186]
let barAlphas: [CGFloat] = [0.34, 0.44]
for (columnIndex, x) in columnXs.prefix(2).enumerated() {
    for offset in barOffsets {
        let barRect = CGRect(x: x + barInset, y: columnY + columnHeight - offset - barHeight,
                             width: barWidth, height: barHeight)
        ctx.addPath(CGPath(roundedRect: barRect, cornerWidth: barRadius, cornerHeight: barRadius, transform: nil))
        ctx.setFillColor(rgb(0xFFFFFF, barAlphas[columnIndex]))
        ctx.fillPath()
    }
}

// 4. 右侧高亮列：顶部暖琥珀橙渐变圆点（#FBBF24 → #D97706），下方深炭色圆头对勾。
let highlightX = columnXs[2]
let dotCenter = CGPoint(x: highlightX + columnWidth / 2, y: columnY + columnHeight - 108)
let dotRadius: CGFloat = 44
ctx.saveGState()
ctx.addPath(CGPath(ellipseIn: CGRect(x: dotCenter.x - dotRadius, y: dotCenter.y - dotRadius,
                                     width: dotRadius * 2, height: dotRadius * 2), transform: nil))
ctx.clip()
ctx.drawLinearGradient(
    verticalGradient(rgb(0xFBBF24), rgb(0xD97706)),
    start: CGPoint(x: dotCenter.x, y: dotCenter.y + dotRadius),
    end: CGPoint(x: dotCenter.x, y: dotCenter.y - dotRadius),
    options: []
)
ctx.restoreGState()

ctx.setStrokeColor(rgb(0x1D1D1F))
ctx.setLineWidth(36)
ctx.setLineCap(.round)
ctx.setLineJoin(.round)
// 对勾：左尖 → 最低顶点 → 右臂上挑（画布坐标 y 向上，顶点 y 最小）。
let baseline = dotCenter.y - dotRadius
let check = CGMutablePath()
check.move(to: CGPoint(x: highlightX + 42, y: baseline - 46))
check.addLine(to: CGPoint(x: highlightX + 76, y: baseline - 96))
check.addLine(to: CGPoint(x: highlightX + 136, y: baseline - 18))
ctx.addPath(check)
ctx.strokePath()

guard let image = ctx.makeImage() else {
    fputs("无法生成位图\n", stderr)
    exit(1)
}
let url = URL(fileURLWithPath: outPath)
guard let destination = CGImageDestinationCreateWithURL(url as CFURL, "public.png" as CFString, 1, nil) else {
    fputs("无法写入 PNG：\(outPath)\n", stderr)
    exit(1)
}
CGImageDestinationAddImage(destination, image, nil)
if !CGImageDestinationFinalize(destination) {
    fputs("PNG 写入失败\n", stderr)
    exit(1)
}
print("已生成 \(outPath)")
