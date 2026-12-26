# imgen Prompt Patterns

Use these patterns to help users produce stable `imgen` prompts. Keep prompts explicit about subject, style, composition, and single-image intent.

## Text-to-image pattern

Template:

```text
生成一张[主体]，[风格/材质]，[场景/背景]，[构图/用途]，单图
```

Example:

```bash
./imgen "生成一张 Q 版小龙吉祥物，白底，适合网页 hero 区域，单图"
```

## Multiple output pattern

Use CLI flags for count and concurrency. Keep the prompt focused on one image concept and ask for one image only. Do not repeat the requested count inside the prompt.

```bash
./imgen --count 4 --concurrency 2 "生成 1 张五更琉璃穿着女仆装在咖啡馆的图，背景干净，单图"
```

## Single-reference image-to-image pattern

Template:

```text
保留主体构图和姿态，把这张图改成[目标风格]，背景更干净，单图
```

Example:

```bash
./imgen --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
```

## Restoration and wallpaper prompts

Choose one [editing workflow](imgen-usage.md#choose-the-edit) based on the requested change. Generate nothing when the aspect ratio and clarity already match and only local resizing is needed.

**Restore the current frame.** Use one `--image` without `--mask`, including for a previously extended wallpaper. Do not paste back the blurry source.

```text
在当前完整画幅内整体去模糊、修复细节，保留原有构图、人物身份、文字与标志。不要继续扩边，不要过度锐化或添加不存在的内容，单图。
```

**Extend and restore together.** Fit the complete image proportionally at the center of a transparent canvas in the requested aspect ratio. Send only that canvas via `--image`. The transparent canvas is a reference and does not require a separate mask. Use a single request.

```text
沿透明边缘自然延展背景，衔接光线、纹理和透视，同时提升整幅图的清晰度，包括中央原图区域。保留完整构图和人物特征，保持文字与标志准确，单图。
```

Whole-image edits can still redraw faces, text or logos. Warn about this risk and check the result. Keep the selected provider. A relay wallpaper example may use `--quality high` if requested and supported. Determine size and model for that request.

**Protect the center and fill margins only.** Reserve `--mask` for explicit masks, localized edits or strict protection. For pixel fidelity, composite the protected area locally and check seams.

```text
仅补全蒙版完全透明的边缘，延续原有背景、光线和透视，保留中央画面与主体，单图。
```

## Two-reference pattern

Use the first image for subject and the second image for style when the user describes that intent.

```bash
./imgen --image ./1.png --image ./2.png "以第一张为主体，采用第二张的风格和材质表现，输出单图"
```

## Useful constraints

Add one or two constraints when they are useful:

- `单图`
- `白底`
- `背景干净`
- `保留主体构图和姿态`
- `统一风格`
- `适合网页 hero 区域`
- `适合品牌资产`
- `高质量 3D 手办渲染风格`

Do not overload the prompt with many unrelated styles. If the user asks for a broad idea, help them choose one coherent style direction.

## OpenClaw prompt guidance

When generating prompts for OpenClaw, return plain text and CLI-ready strings. Do not include Claude-only instructions.

Good OpenClaw-ready prompt:

```text
保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图
```

Good OpenClaw-ready command:

```bash
./imgen --image ./1.png "保留主体构图和姿态，把这张图改成高质量 3D 手办渲染风格，背景更干净，单图"
```
