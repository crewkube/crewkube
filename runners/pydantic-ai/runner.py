# Copyright 2026 The CrewKube Authors.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""A CrewKube runner built on Pydantic AI: an example of a custom runner (runtime contract 1.0).

It serves the runner protocol on 127.0.0.1:8081, sends model calls to the gate's passthrough with the
execution token as the API key, and reaches the agent's tools through the gate's tool route over MCP.
"""

import asyncio
import json
import os
from datetime import datetime, timezone

import uvicorn
from fastmcp.exceptions import McpError, ToolError
from openai import AsyncOpenAI
from pydantic_ai import Agent, NativeOutput, StructuredDict, UsageLimits
from pydantic_ai.exceptions import ModelAPIError, ModelHTTPError, UnexpectedModelBehavior, UsageLimitExceeded
from pydantic_ai.mcp import MCPToolset
from pydantic_ai.messages import ModelRequest, ModelResponse, TextPart, UserPromptPart
from pydantic_ai.models.openai import OpenAIChatModel
from pydantic_ai.profiles.openai import OpenAIModelProfile
from pydantic_ai.providers.openai import OpenAIProvider
from pydantic_ai.settings import ModelSettings
from starlette.applications import Starlette
from starlette.requests import Request
from starlette.responses import JSONResponse
from starlette.routing import Route

CONTRACT = "1.0"
VERSION = "1.0.0"
CONFIG_PATH = os.environ.get("CREWKUBE_AGENT_CONFIG", "/etc/crewkube/agent/config.json")
# JSON-RPC error code of a tool route problem that ends the execution (0002 §4.4).
TOOL_ROUTE_PROBLEM = -32000


class Failure(Exception):
    """A problem the runner answers with (0002 §3.3)."""

    def __init__(self, status: int, code: str, detail: str = "", body: bytes | None = None):
        super().__init__(detail)
        self.status, self.code, self.detail, self.body = status, code, detail, body

    def response(self) -> JSONResponse:
        if self.body is not None:  # the gate's own problem, passed on unchanged
            return JSONResponse(json.loads(self.body), self.status, media_type="application/problem+json")
        body = {"title": self.code, "status": self.status, "code": self.code, "detail": self.detail}
        return JSONResponse(body, self.status, media_type="application/problem+json")


def load_config() -> dict:
    with open(CONFIG_PATH, encoding="utf-8") as f:
        cfg = json.load(f)
    major, minor = CONTRACT.split(".")
    got = cfg.get("contract", "").split(".")
    # A runner accepts a configuration of its own minor version or the next one (0002 §2).
    if len(got) != 2 or got[0] != major or int(got[1]) - int(minor) not in (0, 1):
        raise SystemExit(f"configuration of contract {cfg.get('contract')}, this runner speaks {CONTRACT}")
    return cfg


def user_prompt(value) -> str:
    """The prompt alone for an input of only a prompt, else the input as JSON (like nano)."""
    if isinstance(value, dict) and list(value) == ["prompt"] and isinstance(value["prompt"], str):
        return value["prompt"]
    return json.dumps(value)


def is_text(schema: dict) -> bool:
    """Whether an output schema is the plain-text shape {text: string}."""
    props = schema.get("properties") or {}
    return schema.get("type") == "object" and list(props) == ["text"] and props["text"].get("type") == "string"


async def call_tool(ctx, call, name, args):
    """Turns a tool error into a result the model sees, and a gate problem into the end of the execution."""
    try:
        return await call(name, args)
    except ToolError as e:
        return str(e)
    except McpError as e:
        error = getattr(e, "error", e)
        if getattr(error, "code", None) == TOOL_ROUTE_PROBLEM:
            data = getattr(error, "data", None)
            body = data if isinstance(data, (bytes, str)) else json.dumps(data)
            problem = json.loads(body)
            raise Failure(problem.get("status", 502), problem.get("code", "ToolFailed"), body=body.encode()
                          if isinstance(body, str) else body) from e
        raise


class Runner:
    def __init__(self, cfg: dict):
        self.cfg = cfg
        self.interfaces = {(i["name"], i["version"]): i for i in cfg.get("interfaces", [])}

    def agent(self, iface: dict, token: str, seconds: float) -> tuple[Agent, bool, bool]:
        model_cfg = self.cfg["model"]
        # One client per execution: its API key is the execution token, and no retries, so the gate's
        # budget and the deadline see every call.
        client = AsyncOpenAI(base_url=model_cfg["baseURL"], api_key=token, max_retries=0)
        profile = OpenAIModelProfile(openai_chat_supports_max_completion_tokens=False,
                                     supports_json_schema_output=True)
        model = OpenAIChatModel(model_cfg["name"], provider=OpenAIProvider(openai_client=client), profile=profile)
        settings = ModelSettings()
        s = model_cfg.get("settings") or {}
        if s.get("temperature") is not None:
            settings["temperature"] = s["temperature"]
        if s.get("maxOutputTokens"):
            settings["max_tokens"] = s["maxOutputTokens"]

        output_schema = iface["outputSchema"]
        state_schema = (iface.get("session") or {}).get("stateSchema")
        text = is_text(output_schema) and state_schema is None
        if text:
            output_type = str
        else:
            schema = output_schema
            if state_schema is not None:
                schema = {"type": "object", "required": ["output", "state"],
                          "properties": {"output": output_schema, "state": state_schema}}
            output_type = NativeOutput(StructuredDict(schema, name="output"))

        # A tool call waiting for an approval stays open up to the deadline (0002 §4.3).
        toolset = MCPToolset(self.cfg["gateURL"] + "/internal/mcp", headers={"Authorization": "Bearer " + token},
                             tool_error_behavior="error", process_tool_call=call_tool, read_timeout=seconds)
        instructions = "\n\n".join(p for p in (self.cfg.get("instructions"), iface.get("description"),
                                               iface.get("instructions")) if p)
        agent = Agent(model, output_type=output_type, instructions=instructions or None, toolsets=[toolset],
                      model_settings=settings)
        return agent, text, state_schema is not None

    async def execute(self, req: dict) -> dict:
        iface = self.interfaces.get((req["interface"]["name"], req["interface"]["version"]))
        if iface is None:
            raise Failure(400, "InvalidInput", "unknown interface")
        deadline = datetime.fromisoformat(req["deadline"].replace("Z", "+00:00"))
        seconds = max((deadline - datetime.now(timezone.utc)).total_seconds(), 0)
        agent, text, with_state = self.agent(iface, req["executionToken"], seconds)

        history = []
        for turn in req.get("history") or []:
            history.append(ModelRequest(parts=[UserPromptPart(content=user_prompt(turn["input"]))]))
            history.append(ModelResponse(parts=[TextPart(content=json.dumps(turn["output"]))]))
        instructions = None
        if with_state:
            instructions = "The session state is: " + json.dumps(req.get("state")) + \
                "\nAnswer with the output and the new session state."
        limits = req.get("limits") or {}
        usage = UsageLimits(request_limit=limits.get("modelCalls"), tool_calls_limit=limits.get("toolCalls"),
                            total_tokens_limit=limits.get("tokens"))

        try:
            async with asyncio.timeout(seconds):
                result = await agent.run(user_prompt(req["input"]), message_history=history or None,
                                         instructions=instructions, usage_limits=usage)
        except TimeoutError as e:
            raise Failure(504, "DeadlineExceeded", "the deadline passed") from e
        except UsageLimitExceeded as e:
            raise Failure(422, "BudgetExceeded", str(e)) from e
        except ModelHTTPError as e:
            # The gate's refusal of a provider-run tool ends the execution with its code (0002 §4.2).
            if isinstance(e.body, dict) and e.body.get("code") == "ServerToolNotAllowed":
                raise Failure(400, "ServerToolNotAllowed", str(e.body.get("detail", ""))) from e
            raise Failure(503, "ModelUnavailable", str(e)) from e
        except ModelAPIError as e:
            raise Failure(503, "ModelUnavailable", str(e)) from e
        except UnexpectedModelBehavior as e:
            raise Failure(502, "InvalidOutput", str(e)) from e

        if text:
            return {"output": {"text": result.output}}
        if with_state:
            return {"output": result.output["output"], "state": result.output["state"]}
        return {"output": result.output}


def app(runner: Runner) -> Starlette:
    async def ok(_: Request) -> JSONResponse:
        return JSONResponse({"status": "ok"})

    async def capabilities(_: Request) -> JSONResponse:
        return JSONResponse({"contract": CONTRACT, "harness": "pydantic-ai", "version": VERSION,
                             "protocols": ["openai-chat"], "capabilities": ["history"], "maxConcurrency": 16})

    async def execute(request: Request) -> JSONResponse:
        try:
            req = await request.json()
        except ValueError:
            return Failure(400, "InvalidInput", "not an execute request").response()
        task = asyncio.create_task(runner.execute(req))
        # The gate closes the connection to cancel an execution (0002 §3.4): stop the model call at once.
        while not task.done():
            if await request.is_disconnected():
                task.cancel()
                return JSONResponse({}, 499)
            await asyncio.wait({task}, timeout=0.1)
        try:
            return JSONResponse(task.result())
        except Failure as f:
            return f.response()

    return Starlette(routes=[Route("/health/live", ok), Route("/health/ready", ok),
                             Route("/v1/capabilities", capabilities),
                             Route("/v1/execute", execute, methods=["POST"])])


if __name__ == "__main__":
    uvicorn.run(app(Runner(load_config())), host="127.0.0.1", port=8081, log_level="warning")
