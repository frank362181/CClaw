#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
save_report.py —— 报告/长文本落盘工具（npa-report 技能）

把 LLM 撰写好的报告（Markdown 等）保存到工作区文件，返回实际保存路径。

默认保存到 <bin>/workspace/reports/<filename>（bin = 脚本向上最近名为 bin 的目录，
即服务可执行目录）。每案的建议落点是 <bin>/workspace/reports/<档案号>/，
即 dir="reports/NPA-20261214-XXXXXX" 或直接传 Go 侧算好的 ${spec.report_dir}。

为什么进 reports/：报告是“产物”不是“材料”。若与原始材料混在同一目录，
下一轮 npa_ingest 把整个 case 目录当输入时会把自己上次写的报告读回来当证据，
旧结论被当成既有事实反复强化（ingest 侧也会默认跳过 .md 与 reports/，两道保险）。

边界：dir 可以是相对 workspace 根的路径，也可以是绝对路径（计划执行时传
${spec.report_dir}），但解析后的落点必须仍在 <bin>/workspace 之内 —— 报告不能写到
workspace 之外，也不该写进材料目录（由调用方的 spec 保证）。

调用方式（CClaw 脚本执行器约定：参数 JSON 经 stdin 传入）:
  # 推荐：正文按文件路径传入（报告可任意长，不受参数体积上限影响）
  echo '{"filename":"NPA-20261214-AB12CD_个贷不良资产分析报告_2026-12-14.md",
         "dir":"reports/NPA-20261214-AB12CD",
         "content_file":"/var/folders/…/cclaw-plan/<turn>/draft.md"}' | python3 scripts/save_report.py

  # 兼容：短内容可直接内联（受执行器参数体积上限约束，默认 4MB）
  echo '{"filename":"备注.md","dir":"reports","content":"# 短文档…"}' \
    | python3 scripts/save_report.py

参数优先级：content_file > content（两者至少给一个）。
  为什么优先文件：报告动辄 3 万字（≈90KB），作为参数经 stdin 传入会撞上执行器的
  参数体积上限（实测 64KB 时直接 args too large），故计划执行器把 draft 先落盘，
  这里只按路径读取。

退出码 0=成功（stdout 为保存结果 JSON）；失败退出码非 0，stdout 为 {"error":...}。
"""

import json
import sys
from pathlib import Path

TOOL_NAME = "save_report"
VERSION = "1.2.0"

# 报告产物子目录：报告是“产物”不是“材料”，默认与 case 目录里的原始材料分开，
# 避免下一轮 ingest 把自己上次写的报告当材料读回来（自我污染，见 ingest_router.GENERATED_REPORT_DIR）。
GENERATED_REPORT_DIR = "reports"

# content_file 护栏：只防“误传巨型文件把内存打满”，正常报告在 100KB 量级。
CONTENT_FILE_MAX_BYTES = 32 * 1024 * 1024


def _find_bin_root():
    """从脚本位置向上找第一个名为 bin 的目录（服务可执行目录）。"""
    script = Path(__file__).resolve()
    for parent in script.parents:
        if parent.name == "bin":
            return parent
    return script.parent


def _workspace_root():
    """数据/产物工作区根目录：<bin>/workspace。"""
    return _find_bin_root() / "workspace"


def _resolve_content_file(content_file):
    """把 content_file 解析成可读的绝对路径。

    执行器传入的是绝对路径；这里对相对路径做兜底（先 CWD，再 <bin>/workspace），
    便于人工用命令行直接调试脚本。
    """
    path = Path(content_file).expanduser()
    if path.is_absolute():
        return path

    candidates = [Path.cwd() / path, _workspace_root() / path]
    return next((candidate for candidate in candidates if candidate.exists()), path)


def _read_content(args):
    """解析正文，返回 (content, source)。

    优先级：content_file（按路径读）> content（内联）。
    content_file 一旦给出就必须可读：否则说明上游落盘/传参链路有问题，
    此时回退到 content 会把故障点悄悄挪走，故直接报错。
    """
    content_file = str(args.get("content_file") or "").strip()
    if content_file:
        path = _resolve_content_file(content_file)
        if not path.exists():
            raise ValueError("content_file 不存在: %s" % content_file)
        if path.is_dir():
            raise ValueError("content_file 是目录而不是文件: %s" % content_file)

        try:
            size = path.stat().st_size
        except OSError as exc:
            raise ValueError("content_file 无法读取: %s (%s)" % (content_file, exc))
        if size > CONTENT_FILE_MAX_BYTES:
            raise ValueError(
                "content_file 过大: %d 字节（上限 %d 字节）" % (size, CONTENT_FILE_MAX_BYTES)
            )

        text = path.read_text(encoding="utf-8-sig", errors="replace")
        if not text.strip():
            raise ValueError("content_file 内容为空: %s" % content_file)

        return text, "content_file"

    content = args.get("content")
    if content is None:
        raise ValueError("缺少 content 或 content_file")
    if isinstance(content, bytes):
        content = content.decode("utf-8", "replace")

    return str(content), "content"


def _resolve_target_dir(sub):
    """把 dir 解析成落盘目录。

    dir 可以是相对 workspace 根的路径（推荐，如 reports/NPA-20261214-XXXXXX），
    也可以是绝对路径（计划执行时传 spec.report_dir）。两种情况解析后的落点
    都必须在 <bin>/workspace 之内：报告不允许写到工作区之外。
    """
    workspace = _workspace_root().resolve()
    target = (workspace / sub).resolve() if sub else (workspace / GENERATED_REPORT_DIR).resolve()

    if target != workspace and workspace not in target.parents:
        raise ValueError(
            "dir 必须落在 workspace 之内(workspace=%s): %s" % (workspace, sub)
        )
    return target


def save_report(args):
    filename = str(args.get("filename") or "").strip()
    if not filename:
        raise ValueError("缺少 filename")

    content, source = _read_content(args)

    sub = str(args.get("dir") or "").strip()
    if not sub:
        # 缺省落在 <workspace>/reports/：报告与“材料”分开放，避免被下一轮 ingest 当材料读回来
        sub = GENERATED_REPORT_DIR
    target_dir = _resolve_target_dir(sub)
    target_dir.mkdir(parents=True, exist_ok=True)

    # 防路径穿越：filename 只取 basename
    safe_name = Path(filename).name or "report.txt"
    target = target_dir / safe_name
    target.write_text(content, encoding="utf-8")
    return {
        "saved": True,
        "tool": TOOL_NAME,
        "version": VERSION,
        "name": safe_name,
        "dir": str(target_dir),
        "path": str(target),
        "bytes": len(content.encode("utf-8")),
        "source": source,          # content | content_file（便于审计正文来源）
        "chars": len(content),     # 字符数（中文报告比字节数更直观）
    }


def main():
    try:
        raw = sys.stdin.read() if not sys.stdin.isatty() else "{}"
        args = json.loads(raw) if raw.strip() else {}
    except (ValueError, json.JSONDecodeError) as exc:
        print(json.dumps({"error": "参数不是合法 JSON: %s" % exc}, ensure_ascii=False))
        sys.exit(2)
    try:
        payload = save_report(args)
        print(json.dumps(payload, ensure_ascii=False))
    except Exception as exc:
        print(json.dumps({"error": "%s: %s" % (type(exc).__name__, exc)}, ensure_ascii=False))
        sys.exit(1)


def selftest():
    import json as _json
    import tempfile
    # 验证 workspace 根解析
    assert _find_bin_root().name == "bin"
    assert _workspace_root().name == "workspace"
    # 缺省 dir ⇒ reports/ 子目录（产物与材料分离）
    default_dir = _workspace_root() / GENERATED_REPORT_DIR
    assert default_dir.name == "reports", default_dir
    # 临时目录写入 + 防穿越（filename 只用 basename）
    with tempfile.TemporaryDirectory(prefix="save_report_") as td:
        base = Path(td)
        Path(base, "sub").mkdir()
        payload = save_report({
            "filename": "../跳出.md",
            "dir": "sub",
            "content": "# 测试报告\n内容",
        })
        # 修正目标：save_report 写的是默认 workspace，无法注入 td；此处仅校验返回结构正确性
        assert payload["saved"] is True and payload["bytes"] > 0
        assert payload["source"] == "content", payload
        # 反斜杠/点号清理正确性
        assert Path(payload["name"]).name == payload["name"] and payload["name"] == "跳出.md"
        Path(payload["path"]).unlink(missing_ok=True)  # 别把 selftest 的产物留在真实 workspace 里

        # content_file：按路径读取正文（超过参数体积上限的报告走这条路）
        draft = base / "draft.md"
        draft.write_text("# 大报告\n" + "章节内容。" * 5000, encoding="utf-8")
        payload = save_report({
            "filename": "selftest_content_file.md",
            "dir": "sub",
            "content_file": str(draft),
        })
        assert payload["source"] == "content_file", payload
        assert payload["bytes"] == len(draft.read_bytes()), payload
        Path(payload["path"]).unlink(missing_ok=True)

        # content_file 缺失必须报错，不能静默回退
        try:
            save_report({"filename": "x.md", "dir": "sub", "content_file": str(base / "nope.md")})
            raise AssertionError("missing content_file should fail")
        except ValueError as exc:
            assert "content_file 不存在" in str(exc), exc

        # 落点必须在 workspace 之内：绝对路径（spec.report_dir）放行，越界一律拒绝
        inside = _workspace_root() / GENERATED_REPORT_DIR / "_selftest_archive"
        assert _resolve_target_dir(str(inside)) == inside.resolve()
        for outside in ("../escape", "/etc/cclaw", str(base)):
            try:
                _resolve_target_dir(outside)
                raise AssertionError("dir 越界应被拒绝: %s" % outside)
            except ValueError as exc:
                assert "workspace" in str(exc), exc
    print("selftest ok (%s v%s)" % (TOOL_NAME, VERSION))


if __name__ == "__main__":
    if any(a in ("--selftest", "-t") for a in sys.argv[1:]):
        selftest()
    elif any(a in ("--help", "-h") for a in sys.argv[1:]):
        print(__doc__)
    else:
        main()
