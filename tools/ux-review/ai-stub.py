#!/usr/bin/env python3
"""AI 回放桩：一个 OpenAI 兼容的 /v1/chat/completions 假服务（v6 W0）。

用途：评审用的临时实例没有真实模型时，让 AI 流程（一句话建策略、修改、坏输出）照样能跑。
只用 Python 3 标准库（3.8 起可用），测试机宿主上没有 Node 也能跑。不进产品代码、不进镜像。

匹配规则（tools/ux-review/README.md 第 8c 节）：
  - 匹配键只用“用户原话”，不含系统提示：取请求里最后一条 user 消息，NFKC 归一化并去掉全部空白后算 sha256。
  - 先按整条 user 消息的键精确匹配 fixtures/ai/*.json 里样本的 text；
    落空再看消息里包含哪些样本的原话（W4a 会把原话包进分隔块、修改时拼上当前 spec），取最长的那条；
    若命中的样本里有一条声明了 after=<另一条的 id>（修改样本），优先取它。
  - 连通性探测“连通性测试：请只回复 OK”固定回 OK。
  - 都没命中时回一句固定的“无法理解”，并在日志里打出算出来的键，方便对照。

用法：
  python3 ai-stub.py --host <docker 网桥网关地址> --port <空闲端口>
  python3 ai-stub.py --print-keys                       # 只列出样本的键，不起服务
  python3 ai-stub.py --match "<user 消息>"              # 只看这条消息会命中哪个样本，不起服务
  AI_STUB_UPSTREAM_KEY=... python3 ai-stub.py --host ... --port ... \\
      --record --upstream https://<OpenAI 兼容地址>/v1 --upstream-model <模型名>
录制模式把请求转给真实模型，回答原样返回并存成样本 fixtures/ai/rec-<键前 12 位>.json。
密钥只从环境变量 AI_STUB_UPSTREAM_KEY 读，不写日志、不落盘；样本里不记请求头和上游地址。

故障模式（fix/ai-connection）：请求里的模型 id 以 fault- 开头时不查样本，按模型 id 模拟各种失败，
在设置页把“模型 id”改成下面任一个再点“测试连接”即可（不用保存）：
  fault-think       推理模型：max_tokens < 600 时只有思考、正文为空（finish_reason=length），否则回 OK
  fault-401         密钥无效            fault-402        余额不足
  fault-model       模型 id 不存在（HTTP 400 Model Not Exist）
  fault-429         一直限流（带 Retry-After: 1）       fault-429-once   限流一次、下一次成功（交替）
  fault-503         一直 503            fault-503-once   503 一次、下一次成功（交替）
  fault-reset       一直断连（不回响应直接 RST）        fault-reset-once 断连一次、下一次成功（交替）
  fault-timeout     40 秒不回（超过测试连接的 20 秒空闲超时）
  fault-html        HTTP 200 但回 HTML  fault-empty      HTTP 200 但正文为空

思考参数校验（fix/ai-thinking）：模型 id 写 expect-<档位>（off / low / medium / high / auto）时，
桩按请求的 Host 头认服务商（评审容器用 --add-host api.deepseek.com:host-gateway 之类把真实域名指到桩），
检查请求体里的思考参数是否正是该服务商在该档位下应发的那组（见 EXPECTED_THINKING），不对就回 400 并写明差在哪；
对得上时：关闭 → 不带思考内容、reasoning_tokens=0；开启 → 带 reasoning_content 与 reasoning_tokens。
另有三种“不配合”的服务商（Host 任意）：
  strict-*    请求体里只要有任何思考参数就回 400（Unrecognized request argument），看程序逐级退到不发参数
  nooff-*     不许关闭思考（收到关闭参数回 400），开启参数照收，看程序退到不发参数
  stubborn-*  收下关闭参数但照样思考，看页面提示“已发关闭参数，但模型仍在思考”
"""

import argparse
import datetime
import glob
import hashlib
import ipaddress
import json
import os
import socket
import struct
import sys
import threading
import time
import unicodedata
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_FIXTURES = os.path.join(HERE, "fixtures", "ai")
PROBE_TEXT = "连通性测试：请只回复 OK"
MISS_REPLY = "无法理解这条请求（回放桩里没有对应的样本）。"
MAX_BODY = 1 << 20
ANY_HOSTS = {"0.0.0.0", "::", "", "*"}


def normalize(text):
    """归一化原话：NFKC（全角转半角）后去掉全部空白。"""
    text = unicodedata.normalize("NFKC", str(text or ""))
    return "".join(text.split())


def key_of(text):
    return hashlib.sha256(normalize(text).encode("utf-8")).hexdigest()


def message_text(content):
    """OpenAI 消息的 content 可能是字符串，也可能是 [{type:text,text:...}] 片段列表。"""
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = []
        for part in content:
            if isinstance(part, dict) and isinstance(part.get("text"), str):
                parts.append(part["text"])
        return "\n".join(parts)
    return ""


def last_user_text(body):
    for msg in reversed(body.get("messages") or []):
        if isinstance(msg, dict) and msg.get("role") == "user":
            return message_text(msg.get("content"))
    return ""


def reply_text(reply):
    """样本的 reply 可以直接写字符串，也可以写 JSON 对象（按紧凑 JSON 返回，保留中文）。"""
    if isinstance(reply, str):
        return reply
    return json.dumps(reply, ensure_ascii=False, separators=(",", ":"))


def load_fixtures(directory):
    """读 fixtures 目录下全部样本，返回 (列表, 问题清单)。坏文件跳过并报出来，不让桩起不来。"""
    items, problems = [], []
    for path in sorted(glob.glob(os.path.join(directory, "*.json"))):
        name = os.path.basename(path)
        try:
            with open(path, "r", encoding="utf-8") as fh:
                data = json.load(fh)
        except (OSError, ValueError) as err:
            problems.append("%s: 读不出来（%s）" % (name, err))
            continue
        if not isinstance(data, dict) or not isinstance(data.get("text"), str) or not data["text"].strip() or "reply" not in data:
            problems.append("%s: 缺 text 或 reply" % name)
            continue
        data["_file"] = name
        data["_norm"] = normalize(data["text"])
        data["_key"] = key_of(data["text"])
        data.setdefault("id", os.path.splitext(name)[0])
        items.append(data)
    seen = {}
    for item in items:
        if item["_key"] in seen:
            problems.append("%s 与 %s 的原话归一化后相同" % (item["_file"], seen[item["_key"]]))
        seen[item["_key"]] = item["_file"]
    return items, problems


def match_fixture(fixtures, user_text):
    """按 README 的匹配规则找样本，返回 (样本或 None, 匹配方式)。"""
    norm = normalize(user_text)
    if not norm:
        return None, "empty"
    key = hashlib.sha256(norm.encode("utf-8")).hexdigest()
    for item in fixtures:
        if item["_key"] == key:
            return item, "exact"
    hits = [item for item in fixtures if item["_norm"] and item["_norm"] in norm]
    if not hits:
        return None, "miss"
    # 修改样本（after=另一条的 id）和它的原始样本同时出现时，优先修改样本。
    shadowed = set(item.get("after") for item in hits if item.get("after"))
    preferred = [item for item in hits if item["id"] not in shadowed] or hits
    preferred.sort(key=lambda item: len(item["_norm"]), reverse=True)
    return preferred[0], "contains"


def completion(content, model):
    now = int(time.time())
    return {
        "id": "chatcmpl-stub-%d" % now,
        "object": "chat.completion",
        "created": now,
        "model": model,
        "choices": [{"index": 0, "message": {"role": "assistant", "content": content}, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
    }


def stream_chunks(content, model):
    """stream=true 时按 SSE 返回：角色、内容、结束三块，再加 [DONE]。"""
    now = int(time.time())
    base = {"id": "chatcmpl-stub-%d" % now, "object": "chat.completion.chunk", "created": now, "model": model}
    deltas = [({"role": "assistant"}, None), ({"content": content}, None), ({}, "stop")]
    for delta, finish in deltas:
        chunk = dict(base, choices=[{"index": 0, "delta": delta, "finish_reason": finish}])
        yield ("data: %s\n\n" % json.dumps(chunk, ensure_ascii=False)).encode("utf-8")
    yield b"data: [DONE]\n\n"


def upstream_complete(args, body):
    """录制模式：把请求转给真实模型（强制非流式），只取回答文本。错误信息不带地址和密钥。"""
    key = os.environ.get("AI_STUB_UPSTREAM_KEY", "")
    payload = dict(body)
    payload["stream"] = False
    payload["model"] = args.upstream_model
    request = urllib.request.Request(
        args.upstream.rstrip("/") + "/chat/completions",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    if key:
        request.add_header("Authorization", "Bearer " + key)
    try:
        with urllib.request.urlopen(request, timeout=120) as resp:
            data = json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as err:
        raise RuntimeError("上游返回 HTTP %d" % err.code)
    except (urllib.error.URLError, OSError, ValueError):
        raise RuntimeError("上游请求失败")
    try:
        content = data["choices"][0]["message"]["content"]
    except (KeyError, IndexError, TypeError):
        raise RuntimeError("上游没有返回文本回答")
    if not isinstance(content, str) or not content.strip():
        raise RuntimeError("上游没有返回文本回答")
    return content


def save_recording(args, user_text, content):
    key = key_of(user_text)
    path = os.path.join(args.fixtures, "rec-%s.json" % key[:12])
    data = {
        "id": "rec-%s" % key[:12],
        "kind": "recorded",
        "text": user_text,
        "model": args.upstream_model,
        "recordedAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "expect": "录制样本：text 是当时整条 user 消息，必要时改成用户原话（匹配键只用原话）。",
        "reply": content,
    }
    with open(path, "w", encoding="utf-8") as fh:
        json.dump(data, fh, ensure_ascii=False, indent=2)
        fh.write("\n")
    return os.path.basename(path)


def log(message):
    stamp = datetime.datetime.now().strftime("%H:%M:%S")
    sys.stdout.write("%s %s\n" % (stamp, message))
    sys.stdout.flush()


FAULT_COUNTS = {}
FAULT_LOCK = threading.Lock()


def fault_turn(model):
    """交替型故障的计数：第 1、3、5… 次失败，第 2、4… 次成功。"""
    with FAULT_LOCK:
        FAULT_COUNTS[model] = FAULT_COUNTS.get(model, 0) + 1
        return FAULT_COUNTS[model]


def error_body(message, code=None, etype="invalid_request_error"):
    return {"error": {"message": message, "type": etype, "code": code}}


THINKING_KEYS = ("thinking", "enable_thinking", "thinking_budget", "chat_template_kwargs", "reasoning_effort", "reasoning")
GENERIC_OFF = {"thinking": {"type": "disabled"}, "enable_thinking": False, "chat_template_kwargs": {"enable_thinking": False}}
BUDGET = {"low": 1024, "medium": 4096, "high": 8192}

# 与 internal/ai/thinking.go 的 providerHosts / thinkingParams 对应。
PROVIDER_HOSTS = {
    "api.deepseek.com": "deepseek",
    "dashscope.aliyuncs.com": "enable_thinking", "dashscope-intl.aliyuncs.com": "enable_thinking",
    "api.siliconflow.cn": "enable_thinking", "api.siliconflow.com": "enable_thinking",
    "api.openai.com": "openai", "openrouter.ai": "openrouter",
    "api.moonshot.cn": "thinking_type", "api.moonshot.ai": "thinking_type",
    "open.bigmodel.cn": "thinking_type", "api.z.ai": "thinking_type",
}


def dialect_of(host):
    host = (host or "").split(":")[0].lower()
    if host.endswith(".volces.com"):
        return "thinking_type"
    return PROVIDER_HOSTS.get(host, "generic")


def expected_thinking(dialect, level):
    """某服务商在某档位下应发的思考参数（auto 为空）。"""
    if level == "auto":
        return {}
    off = level == "off"
    if dialect == "deepseek":
        if off:
            return {"thinking": {"type": "disabled"}}
        return {"thinking": {"type": "enabled"}, "reasoning_effort": {"low": "low", "medium": "high", "high": "max"}[level]}
    if dialect == "thinking_type":
        return {"thinking": {"type": "disabled" if off else "enabled"}}
    if dialect == "enable_thinking":
        return {"enable_thinking": False} if off else {"enable_thinking": True, "thinking_budget": BUDGET[level]}
    if dialect == "openai":
        return {"reasoning_effort": "none" if off else level}
    if dialect == "openrouter":
        return {"reasoning": {"effort": "none" if off else level}}
    return dict(GENERIC_OFF) if off else {"reasoning_effort": level}


def thinking_of(body):
    return {k: body[k] for k in THINKING_KEYS if k in body}


def asks_off(params):
    """请求体是否在要求关闭思考（任一种写法）。"""
    th = params.get("thinking")
    if isinstance(th, dict) and th.get("type") == "disabled":
        return True
    if params.get("enable_thinking") is False:
        return True
    ctk = params.get("chat_template_kwargs")
    if isinstance(ctk, dict) and ctk.get("enable_thinking") is False:
        return True
    if params.get("reasoning_effort") in ("none", "minimal"):
        return True
    rs = params.get("reasoning")
    return isinstance(rs, dict) and rs.get("effort") == "none"


def thinking_reply(model, thinks):
    data = completion("OK", model)
    if thinks:
        data["choices"][0]["message"]["reasoning_content"] = "用户让我只回复 OK。"
    data["usage"] = {"prompt_tokens": 12, "completion_tokens": 1 + (37 if thinks else 0), "total_tokens": 13 + (37 if thinks else 0),
                     "completion_tokens_details": {"reasoning_tokens": 37 if thinks else 0}}
    return data


def make_handler(args):
    class Handler(BaseHTTPRequestHandler):
        server_version = "mt-ai-stub/1"
        protocol_version = "HTTP/1.1"

        def log_message(self, fmt, *rest):  # 默认的访问日志带客户端地址，这里不打
            pass

        def send_json(self, status, data):
            raw = json.dumps(data, ensure_ascii=False).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def finish(self):
            try:
                super().finish()
            except OSError:  # 故障模式主动断开的连接
                pass

        def reset_connection(self):
            """不回任何响应，直接以 RST 关闭连接（模拟连接被重置）。"""
            try:
                self.connection.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
                self.connection.close()
            except OSError:
                pass
            self.close_connection = True

        def fault(self, model, body):
            """按模型 id 模拟故障；返回 True 表示已处理。"""
            turn = fault_turn(model)
            failing = not model.endswith("-once") or turn % 2 == 1
            base = model[:-len("-once")] if model.endswith("-once") else model
            log("fault %s turn=%d failing=%s max_tokens=%s" % (model, turn, failing, body.get("max_tokens")))
            if base == "fault-think":
                max_tokens = body.get("max_tokens") or 0
                data = completion("OK", model)
                data["choices"][0]["message"]["reasoning_content"] = "用户让我只回复 OK，那我就回复 OK。"
                if isinstance(max_tokens, int) and 0 < max_tokens < 600:
                    data["choices"][0]["message"]["content"] = ""
                    data["choices"][0]["finish_reason"] = "length"
                self.send_json(200, data)
            elif not failing:
                self.send_json(200, completion("OK", model))
            elif base == "fault-401":
                self.send_json(401, error_body("Authentication Fails, Your api key: ****abcd is invalid", "invalid_request_error", "authentication_error"))
            elif base == "fault-402":
                self.send_json(402, error_body("Insufficient Balance", "invalid_request_error"))
            elif base == "fault-model":
                self.send_json(400, error_body("Model Not Exist", "invalid_request_error"))
            elif base == "fault-429":
                raw = json.dumps(error_body("Rate limit reached for requests", "rate_limit_exceeded")).encode("utf-8")
                self.send_response(429)
                self.send_header("Content-Type", "application/json")
                self.send_header("Retry-After", "1")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            elif base == "fault-503":
                self.send_json(503, error_body("Service Unavailable: the server is busy", "server_error", "server_error"))
            elif base == "fault-reset":
                self.reset_connection()
            elif base == "fault-timeout":
                time.sleep(40)
                self.send_json(200, completion("OK（太晚了）", model))
            elif base == "fault-html":
                raw = b"<html><body>502 Bad Gateway</body></html>"
                self.send_response(200)
                self.send_header("Content-Type", "text/html")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
            elif base == "fault-empty":
                self.send_json(200, completion("", model))
            else:
                self.send_json(200, completion("OK", model))
            return True

        def thinking_check(self, model, body):
            params = thinking_of(body)
            dialect = dialect_of(self.headers.get("Host"))
            mode = model.split("-")[0]
            seen = json.dumps(params, ensure_ascii=False, sort_keys=True)
            if mode == "expect":
                level = model.split("-", 1)[1] if "-" in model else "off"
                want = expected_thinking(dialect, level)
                ok = params == want
                log("thinking %s dialect=%s level=%s ok=%s got=%s" % (model, dialect, level, ok, seen))
                if not ok:
                    return self.send_json(400, error_body("stub: %s 在 %s 档应收到 %s，实际收到 %s" % (dialect, level, json.dumps(want, ensure_ascii=False, sort_keys=True), seen)))
                return self.send_json(200, thinking_reply(model, level not in ("off",)))
            log("thinking %s dialect=%s got=%s" % (model, dialect, seen))
            if mode == "strict" and params:
                return self.send_json(400, error_body("Unrecognized request argument supplied: %s" % ", ".join(sorted(params))))
            if mode == "nooff" and asks_off(params):
                return self.send_json(400, error_body("thinking cannot be disabled for this model"))
            thinks = mode == "stubborn" or not asks_off(params)
            return self.send_json(200, thinking_reply(model, thinks))

        def do_GET(self):
            path = self.path.split("?", 1)[0].rstrip("/")
            if path.endswith("/models"):
                return self.send_json(200, {"object": "list", "data": [{"id": args.model, "object": "model", "owned_by": "mt-ai-stub"}]})
            if path in ("", "/healthz"):
                fixtures, problems = load_fixtures(args.fixtures)
                return self.send_json(200, {"ok": True, "fixtures": len(fixtures), "problems": problems, "record": args.record})
            return self.send_json(404, {"error": {"message": "not found"}})

        def do_POST(self):
            path = self.path.split("?", 1)[0].rstrip("/")
            if not path.endswith("/chat/completions"):
                return self.send_json(404, {"error": {"message": "not found"}})
            try:
                length = int(self.headers.get("Content-Length") or 0)
            except ValueError:
                length = -1
            if length <= 0 or length > MAX_BODY:
                return self.send_json(400, {"error": {"message": "bad request"}})
            try:
                body = json.loads(self.rfile.read(length).decode("utf-8"))
            except ValueError:
                return self.send_json(400, {"error": {"message": "bad json"}})
            if not isinstance(body, dict):
                return self.send_json(400, {"error": {"message": "bad json"}})
            model = str(body.get("model") or "")
            if model.startswith("fault-"):
                return self.fault(model, body)
            if model.split("-")[0] in ("expect", "strict", "nooff", "stubborn"):
                return self.thinking_check(model, body)
            user_text = last_user_text(body)
            stream = body.get("stream") is True
            key = key_of(user_text)[:12]
            if normalize(user_text) == normalize(PROBE_TEXT):
                content, how = "OK", "probe"
            elif args.record:
                try:
                    content = upstream_complete(args, body)
                except RuntimeError as err:
                    log("record failed key=%s: %s" % (key, err))
                    return self.send_json(502, {"error": {"message": str(err)}})
                how = "recorded -> %s" % save_recording(args, user_text, content)
            else:
                fixtures, problems = load_fixtures(args.fixtures)
                for problem in problems:
                    log("fixture problem: %s" % problem)
                item, how = match_fixture(fixtures, user_text)
                if item is None:
                    content = MISS_REPLY
                else:
                    content = reply_text(item["reply"])
                    how = "%s %s" % (how, item["id"])
            preview = normalize(user_text)[:40]
            log("%s key=%s stream=%s text=%s" % (how, key, stream, preview))
            if not stream:
                return self.send_json(200, completion(content, args.model))
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream; charset=utf-8")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "close")
            self.end_headers()
            for chunk in stream_chunks(content, args.model):
                self.wfile.write(chunk)
                self.wfile.flush()
            self.close_connection = True

    return Handler


def parse_args(argv):
    p = argparse.ArgumentParser(description="OpenAI 兼容的 AI 回放桩（v6 W0），只用标准库。")
    p.add_argument("--host", help="监听地址：测试机上填 docker 网桥网关地址，不要填 0.0.0.0")
    p.add_argument("--port", type=int, help="监听端口（空闲端口）")
    p.add_argument("--fixtures", default=DEFAULT_FIXTURES, help="样本目录，默认 fixtures/ai")
    p.add_argument("--model", default="replay", help="回答里写的模型名，默认 replay")
    p.add_argument("--print-keys", action="store_true", help="列出样本的 id、键和原话后退出")
    p.add_argument("--match", metavar="TEXT", help="不起服务，只打印这条 user 消息会命中哪个样本（JSON）")
    p.add_argument("--record", action="store_true", help="录制模式：转给真实模型并把回答存成样本")
    p.add_argument("--upstream", help="录制模式的上游地址（OpenAI 兼容，通常以 /v1 结尾）")
    p.add_argument("--upstream-model", help="录制模式的上游模型名")
    args = p.parse_args(argv)
    if args.print_keys or args.match is not None:
        return args
    if not args.host or not args.port:
        p.error("必须同时给 --host 和 --port（--host 填 docker 网桥网关地址）")
    if args.host.strip() in ANY_HOSTS:
        p.error("不允许监听全部网卡（%s）：只监听 docker 网桥网关地址" % args.host)
    try:
        ip = ipaddress.ip_address(args.host.strip())
    except ValueError:
        p.error("--host 须为 IP 地址（docker 网桥网关地址），不收主机名：%s" % args.host)
    if not (ip.is_private or ip.is_loopback) or ip.is_unspecified:
        p.error("--host 须为私网或回环地址（docker 网桥网关地址），不监听对外网卡：%s" % args.host)
    if args.record:
        if not args.upstream or not args.upstream_model:
            p.error("录制模式需要 --upstream 和 --upstream-model；密钥放环境变量 AI_STUB_UPSTREAM_KEY")
        if not args.upstream.startswith(("http://", "https://")):
            p.error("--upstream 须为 http/https 地址")
    return args


def main(argv=None):
    for stream in (sys.stdout, sys.stderr):  # Windows 控制台默认不是 UTF-8，中文原话会打不出来
        if hasattr(stream, "reconfigure"):
            stream.reconfigure(encoding="utf-8", errors="replace")
    args = parse_args(sys.argv[1:] if argv is None else argv)
    fixtures, problems = load_fixtures(args.fixtures)
    if args.match is not None:
        item, how = match_fixture(fixtures, args.match)
        print(json.dumps({"id": item["id"] if item else None, "how": how, "key": key_of(args.match),
                          "reply": reply_text(item["reply"]) if item else MISS_REPLY}, ensure_ascii=False))
        return 0
    if args.print_keys:
        for item in fixtures:
            print("%-22s %s  %s" % (item["id"], item["_key"][:12], item["text"]))
        for problem in problems:
            print("问题：%s" % problem)
        return 1 if problems else 0
    for problem in problems:
        log("fixture problem: %s" % problem)
    server = ThreadingHTTPServer((args.host, args.port), make_handler(args))
    server.daemon_threads = True
    log("mt ai-stub listening on %s:%d, %d fixtures, record=%s, pid=%d" % (args.host, args.port, len(fixtures), args.record, os.getpid()))
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
