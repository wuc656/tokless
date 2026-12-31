package headroom

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HoangP8/tokless/internal/util"
)

const (
	cloudCodePatchMarker            = "gemini:tool_schema_compaction"
	cloudCodeGeminiRoutingMarker    = "tokless:antigravity_routing_v1"
	cloudCodeGeminiNonStreamMarker  = "tokless:cloudcode_generate_v2"
	cloudCodeGeminiFRLosslessMarker = "gemini:fr_lossless_compaction"
	cloudCodeRouteSpecsMarker       = "handle_google_cloudcode_generate"
	cloudCodeRuntimePatchMarker     = "tokless:cloudcode_runtime_v2"
	cloudCodeRoutesPatchMarker      = "tokless:cloudcode_routes_v4"
	cloudCodeStreamingPatchMarker   = "tokless:binary_streaming_passthrough_v1"
	cloudCodePrefixTrackerMarker    = "tokless:restore_frozen_prefix_v1"
	cloudCodeSSEUsageMarker         = "tokless:cloudcode_sse_usage_v1"
)

func cloudCodePatchRootsInDirs(dirs []string, rel ...string) []string {
	var patterns []string
	for _, tools := range dirs {
		posixArgs := append([]string{tools, "headroom-ai", "lib", "python*", "site-packages"}, rel...)
		winArgs := append([]string{tools, "headroom-ai", "Lib", "site-packages"}, rel...)
		patterns = append(patterns, filepath.Join(posixArgs...), filepath.Join(winArgs...))
	}
	return patterns
}

func cloudCodePatchRootsFor(rel ...string) []string {
	return cloudCodePatchRootsInDirs(util.HeadroomUVToolDirs(), rel...)
}

func cloudCodeStatusToolDirs() []string {
	managedTools := util.HeadroomPathsResolved().Tools
	if util.Exists(filepath.Join(managedTools, "headroom-ai")) {
		return []string{managedTools}
	}
	return util.HeadroomUVToolDirs()
}

// ShadowedGlobalUVHeadroomDirs returns global uv headroom-ai install directories that
// are shadowed by Tokless's dedicated Headroom installation.
func ShadowedGlobalUVHeadroomDirs() []string {
	if util.IsRunningInTest() && !util.HasHomeOverride() {
		return nil
	}
	managedTools := util.HeadroomPathsResolved().Tools
	if !util.Exists(filepath.Join(managedTools, "headroom-ai")) {
		return nil
	}
	var shadowed []string
	for _, dir := range util.HeadroomUVToolDirs() {
		if util.EqualPaths(dir, managedTools) {
			continue
		}
		candidate := filepath.Join(dir, "headroom-ai")
		if util.Exists(candidate) {
			shadowed = append(shadowed, candidate)
		}
	}
	return shadowed
}

// UninstallGlobalUVHeadroom removes redundant global uv headroom-ai installations while
// leaving Tokless's dedicated Headroom installation untouched.
func UninstallGlobalUVHeadroom() error {
	if util.IsRunningInTest() || util.HasHomeOverride() {
		return nil
	}
	shadowed := ShadowedGlobalUVHeadroomDirs()
	if len(shadowed) == 0 {
		return nil
	}
	uv := util.Which("uv")
	if uv == "" {
		if p := util.HeadroomPathsResolved().UV; util.Exists(p) {
			uv = p
		}
	}
	if uv == "" {
		return fmt.Errorf("uv not found on PATH; run `uv tool uninstall headroom-ai` manually")
	}
	for _, pkgDir := range shadowed {
		toolDir := filepath.Dir(pkgDir)
		res := util.Run(uv, []string{"tool", "uninstall", "headroom-ai"}, util.RunOptions{
			Capture: true,
			Env:     []string{"UV_TOOL_DIR=" + toolDir},
		})
		if res.Code != 0 {
			msg := strings.TrimSpace(res.Stderr)
			if msg == "" {
				msg = strings.TrimSpace(res.Stdout)
			}
			return fmt.Errorf("uv tool uninstall headroom-ai (%s): %s", toolDir, msg)
		}
	}
	return nil
}

func cloudCodePatchRoots() []string {
	return cloudCodePatchRootsFor("headroom", "proxy", "handlers", "gemini.py")
}

func cloudCodeRoutesPatchRoots() []string {
	return cloudCodePatchRootsFor("headroom", "providers", "proxy_routes.py")
}

func writePatchedFile(path string, patched []byte) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if err := util.WriteFileAtomic(path, string(patched), info.Mode().Perm()); err != nil {
		return false, err
	}
	return true, nil
}

type patchReplacement struct {
	old []byte
	new []byte
}

func applyAtomicReplacements(path, marker string, replacements []patchReplacement) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(marker)) {
		return false, nil
	}

	patched := data
	for _, r := range replacements {
		if bytes.Count(patched, r.old) != 1 {
			return false, nil
		}
		patched = bytes.Replace(patched, r.old, r.new, 1)
	}
	return writePatchedFile(path, patched)
}

func patchCloudCodeGemini(path string) (bool, error) {
	oldToolsBlock := []byte("        if not _decision.bypass_header_set and isinstance(tools_before, list) and tools_before:\n            try:\n                from headroom.proxy.tool_schema_compaction import compact_tools\n\n                compacted_payload, tools_modified, _, _ = compact_tools(\n                    {\"tools\": tools_before}\n                )\n                tools_after = compacted_payload.get(\"tools\", tools_before)\n                if tools_modified:\n                    request_payload[\"tools\"] = tools_after\n            except Exception:\n                tools_modified = False\n                tools_after = tools_before\n                logger.debug(\"Cloud Code tool schema compaction skipped\", exc_info=True)\n            if tools_modified:\n                try:\n                    _tool_tokens_before = tokenizer.count_text(\n                        json.dumps(tools_before, default=str)\n                    )\n                    _tool_tokens_after = tokenizer.count_text(\n                        json.dumps(tools_after, default=str)\n                    )\n                except Exception:\n                    logger.debug(\"Cloud Code tool token recount skipped\", exc_info=True)\n")
	newToolsBlock := []byte("        if not _decision.bypass_header_set and isinstance(tools_before, list) and tools_before:\n            # _cc_tools_cache_v1\n            _tools_cache_key = None\n            _tools_cache = getattr(self, \"_cloudcode_tools_cache\", None)\n            if not isinstance(_tools_cache, dict):\n                _tools_cache = {}\n                setattr(self, \"_cloudcode_tools_cache\", _tools_cache)\n            try:\n                import copy as _cc_copy\n                import hashlib as _cc_hashlib\n\n                _tools_cache_key = _cc_hashlib.sha256(\n                    json.dumps(tools_before, sort_keys=True, default=str).encode(\"utf-8\")\n                ).hexdigest()\n            except Exception:\n                _tools_cache_key = None\n            _cached_tools = _tools_cache.get(_tools_cache_key) if _tools_cache_key is not None else None\n            if _cached_tools is not None:\n                tools_after, tools_modified, _tool_tokens_before, _tool_tokens_after = _cached_tools\n                if tools_modified:\n                    tools_after = _cc_copy.deepcopy(tools_after)\n                    request_payload[\"tools\"] = tools_after\n            else:\n                try:\n                    from headroom.proxy.tool_schema_compaction import compact_tools\n\n                    compacted_payload, tools_modified, _, _ = compact_tools(\n                        {\"tools\": tools_before}\n                    )\n                    tools_after = compacted_payload.get(\"tools\", tools_before)\n                    if tools_modified:\n                        request_payload[\"tools\"] = tools_after\n                except Exception:\n                    tools_modified = False\n                    tools_after = tools_before\n                    logger.debug(\"Cloud Code tool schema compaction skipped\", exc_info=True)\n                if tools_modified:\n                    try:\n                        _tool_tokens_before = tokenizer.count_text(\n                            json.dumps(tools_before, default=str)\n                        )\n                        _tool_tokens_after = tokenizer.count_text(\n                            json.dumps(tools_after, default=str)\n                        )\n                    except Exception:\n                        logger.debug(\"Cloud Code tool token recount skipped\", exc_info=True)\n                if _tools_cache_key is not None:\n                    if len(_tools_cache) >= 32:\n                        _tools_cache.pop(next(iter(_tools_cache)), None)\n                    _tools_cache[_tools_cache_key] = (\n                        _cc_copy.deepcopy(tools_after) if tools_modified else None,\n                        tools_modified,\n                        _tool_tokens_before,\n                        _tool_tokens_after,\n                    )\n")

	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte("_cc_tools_cache_v1")) {
		return false, nil
	}
	if bytes.Contains(data, []byte(cloudCodePatchMarker)) {
		if bytes.Count(data, oldToolsBlock) != 1 {
			return false, nil
		}
		return writePatchedFile(path, bytes.Replace(data, oldToolsBlock, newToolsBlock, 1))
	}

	return applyAtomicReplacements(path, cloudCodePatchMarker, []patchReplacement{
		{[]byte("        contents = request_payload.get(\"contents\", [])\n"), []byte("        contents = request_payload.get(\"contents\", [])\n        tools_before = request_payload.get(\"tools\")\n        tools_after = tools_before\n        tools_modified = False\n")},
		{[]byte("        if not messages:\n            original_tokens = 0\n        optimized_messages = messages\n"), []byte("        if not messages:\n            original_tokens = 0\n        _tool_tokens_before = 0\n        _tool_tokens_after = 0\n        optimized_messages = messages\n")},
		{[]byte("            if not is_antigravity:\n                if optimized_system:\n                    request_payload[\"systemInstruction\"] = optimized_system\n                elif \"systemInstruction\" in request_payload:\n                    del request_payload[\"systemInstruction\"]\n\n        tokens_saved = original_tokens - optimized_tokens\n        optimization_latency = (time.time() - start_time) * 1000\n        base_url = self._resolve_cloudcode_base_url(is_antigravity)\n"), []byte("            if optimized_system:\n                request_payload[\"systemInstruction\"] = optimized_system\n\n" + string(newToolsBlock) + "\n        if 0 < _tool_tokens_after < _tool_tokens_before:\n            original_tokens += _tool_tokens_before\n            optimized_tokens += _tool_tokens_after\n            transforms_applied.append(\"gemini:tool_schema_compaction\")\n        tokens_saved = max(0, original_tokens - optimized_tokens)\n        optimization_latency = (time.time() - start_time) * 1000\n        base_url = self._resolve_cloudcode_base_url(is_antigravity)\n")},
	})
}

func patchCloudCodeGeminiNonStream(path string) (bool, error) {
	oldHead := []byte("    async def handle_google_cloudcode_stream(\n        self,\n        request: Request,\n    ) -> StreamingResponse | JSONResponse:\n        \"\"\"Handle Pi/OpenClaw Google Cloud Code Assist and Antigravity streaming requests.\"\"\"\n        from fastapi import HTTPException\n        from fastapi.responses import JSONResponse\n\n        from headroom.proxy.helpers import _read_request_json\n        from headroom.utils import extract_user_query\n\n        start_time = time.time()\n        request_id = await self._next_request_id()\n\n        try:\n            body = await _read_request_json(request)\n")
	oldHead047 := []byte("    async def handle_google_cloudcode_stream(\n        self,\n        request: Request,\n    ) -> StreamingResponse | JSONResponse:\n        \"\"\"Handle Pi/OpenClaw Google Cloud Code Assist and Antigravity streaming requests.\"\"\"\n        from fastapi import HTTPException\n        from fastapi.responses import JSONResponse\n\n        from headroom.proxy.helpers import _read_request_json\n\n        start_time = time.time()\n        request_id = await self._next_request_id()\n\n        try:\n            body = await _read_request_json(request)\n")
	newHead := []byte("    async def handle_google_cloudcode_stream(\n        self,\n        request: Request,\n        *,\n        stream: bool = True,\n    ) -> Response | StreamingResponse | JSONResponse:\n        \"\"\"Handle Pi/OpenClaw Google Cloud Code Assist and Antigravity streaming requests.\"\"\"\n        from fastapi import HTTPException\n        from fastapi.responses import JSONResponse\n\n        from headroom.proxy.helpers import _read_request_json\n        from headroom.utils import extract_user_query\n\n        _req_ct = request.headers.get(\"content-type\", \"\").lower()\n        if _req_ct.startswith((\"application/connect+\", \"application/grpc\", \"application/proto\")):\n            from headroom.proxy.request_scope import normalize_request_path\n\n            normalize_request_path(\n                request,\n                \"/v1internal:streamGenerateContent\" if stream else \"/v1internal:generateContent\",\n            )\n            _is_ag = self._is_cloudcode_antigravity_request({}, dict(request.headers.items()))\n            _fallback_base = self._resolve_cloudcode_base_url(_is_ag)\n            if stream or _req_ct.startswith((\"application/connect+\", \"application/grpc\")):\n                return await self._handle_streaming_passthrough(\n                    request=request,\n                    base_url=_fallback_base,\n                    endpoint_name=\"cloudcode_stream\",\n                    provider=\"gemini\",\n                )\n            return await self.handle_passthrough(\n                request,\n                _fallback_base,\n                \"cloudcode_passthrough\",\n                \"gemini\",\n            )\n\n        start_time = time.time()\n        request_id = await self._next_request_id()\n\n        try:\n            body = await _read_request_json(request)\n")
	newHead047 := []byte("    async def handle_google_cloudcode_stream(\n        self,\n        request: Request,\n        *,\n        stream: bool = True,\n    ) -> Response | StreamingResponse | JSONResponse:\n        \"\"\"Handle Pi/OpenClaw Google Cloud Code Assist and Antigravity streaming requests.\"\"\"\n        from fastapi import HTTPException\n        from fastapi.responses import JSONResponse\n\n        from headroom.proxy.helpers import _read_request_json\n\n        _req_ct = request.headers.get(\"content-type\", \"\").lower()\n        if _req_ct.startswith((\"application/connect+\", \"application/grpc\", \"application/proto\")):\n            from headroom.proxy.request_scope import normalize_request_path\n\n            normalize_request_path(\n                request,\n                \"/v1internal:streamGenerateContent\" if stream else \"/v1internal:generateContent\",\n            )\n            _is_ag = self._is_cloudcode_antigravity_request({}, dict(request.headers.items()))\n            _fallback_base = self._resolve_cloudcode_base_url(_is_ag)\n            if stream or _req_ct.startswith((\"application/connect+\", \"application/grpc\")):\n                return await self._handle_streaming_passthrough(\n                    request=request,\n                    base_url=_fallback_base,\n                    endpoint_name=\"cloudcode_stream\",\n                    provider=\"gemini\",\n                )\n            return await self.handle_passthrough(\n                request,\n                _fallback_base,\n                \"cloudcode_passthrough\",\n                \"gemini\",\n            )\n\n        start_time = time.time()\n        request_id = await self._next_request_id()\n\n        try:\n            body = await _read_request_json(request)\n")

	oldTail := []byte("        stream_url = f\"{base_url}/v1internal:streamGenerateContent\"\n        if request.url.query:\n            stream_url = f\"{stream_url}?{request.url.query}\"\n\n        return await self._stream_response(\n            stream_url,\n            headers,\n            body,\n            \"gemini\",\n            model,\n            request_id,\n            original_tokens,\n            optimized_tokens,\n            tokens_saved,\n            transforms_applied,\n            tags,\n            optimization_latency,\n            prefix_tracker=gemini_prefix_tracker,\n            original_messages=messages,\n        )\n")
	oldTail046 := []byte("        stream_url = f\"{base_url}/v1internal:streamGenerateContent\"\n        if request.url.query:\n            stream_url = f\"{stream_url}?{request.url.query}\"\n\n        return await self._stream_response(\n            stream_url,\n            headers,\n            body,\n            \"gemini\",\n            model,\n            request_id,\n            original_tokens,\n            optimized_tokens,\n            tokens_saved,\n            transforms_applied,\n            tags,\n            optimization_latency,\n            prefix_tracker=gemini_prefix_tracker,\n            original_messages=messages,\n            conversation_key=self._gemini_conversation_key(gemini_prefix_tracker),\n            # None on a bypassed turn: its 0 is not the running total.\n            conversation_tokens_saved=(max(0, tokens_saved) if _decision.should_compress else None),\n        )\n")
	newTail := []byte("        _endpoint_path = (\n            \"/v1internal:streamGenerateContent\" if stream else \"/v1internal:generateContent\"\n        )\n        stream_url = f\"{base_url}{_endpoint_path}\"\n        if request.url.query:\n            stream_url = f\"{stream_url}?{request.url.query}\"\n\n        if stream or request.query_params.get(\"alt\", \"\").lower() == \"sse\":\n            return await self._stream_response(\n                stream_url,\n                headers,\n                body,\n                \"gemini\",\n                model,\n                request_id,\n                original_tokens,\n                optimized_tokens,\n                tokens_saved,\n                transforms_applied,\n                tags,\n                optimization_latency,\n                prefix_tracker=gemini_prefix_tracker,\n                original_messages=messages,\n            )\n")
	newTail046 := []byte("        _endpoint_path = (\n            \"/v1internal:streamGenerateContent\" if stream else \"/v1internal:generateContent\"\n        )\n        stream_url = f\"{base_url}{_endpoint_path}\"\n        if request.url.query:\n            stream_url = f\"{stream_url}?{request.url.query}\"\n\n        if stream or request.query_params.get(\"alt\", \"\").lower() == \"sse\":\n            return await self._stream_response(\n                stream_url,\n                headers,\n                body,\n                \"gemini\",\n                model,\n                request_id,\n                original_tokens,\n                optimized_tokens,\n                tokens_saved,\n                transforms_applied,\n                tags,\n                optimization_latency,\n                prefix_tracker=gemini_prefix_tracker,\n                original_messages=messages,\n                conversation_key=self._gemini_conversation_key(gemini_prefix_tracker),\n                # None on a bypassed turn: its 0 is not the running total.\n                conversation_tokens_saved=(max(0, tokens_saved) if _decision.should_compress else None),\n            )\n")
	newTailRest := []byte("\n        from fastapi.responses import Response\n\n        for _hop_key in (\n            \"host\",\n            \"content-length\",\n            \"connection\",\n            \"keep-alive\",\n            \"proxy-connection\",\n            \"transfer-encoding\",\n            \"upgrade\",\n            \"te\",\n        ):\n            headers.pop(_hop_key, None)\n        client = classify_client(headers)\n        try:\n            response = await self._retry_request(\"POST\", stream_url, headers, body)\n        except Exception as e:\n            await self.metrics.record_failed(provider=\"gemini\")\n            log_request_failure(\n                request_id, \"Cloud Code Assist request\", e, provider=\"gemini\", model=model\n            )\n            return JSONResponse(\n                status_code=502,\n                content={\n                    \"error\": {\n                        \"message\": \"An error occurred while processing your request. Please try again.\",\n                        \"code\": 502,\n                    }\n                },\n            )\n\n        total_latency = (time.time() - start_time) * 1000\n        response_content = response.content\n        resp_json: dict[str, Any] | None = None\n        total_input_tokens = optimized_tokens\n        provider_prompt_tokens = 0\n        output_tokens = 0\n        cache_read_tokens = 0\n        try:\n            parsed = response.json()\n            if isinstance(parsed, dict):\n                resp_json = parsed\n                inner = (\n                    parsed.get(\"response\")\n                    if isinstance(parsed.get(\"response\"), dict)\n                    else parsed\n                )\n                usage = inner.get(\"usageMetadata\", {}) if isinstance(inner, dict) else {}\n                if not isinstance(usage, dict):\n                    usage = {}\n                if usage.get(\"promptTokenCount\") is not None:\n                    total_input_tokens = int(usage[\"promptTokenCount\"])\n                    provider_prompt_tokens = total_input_tokens\n                output_tokens = gemini_output_tokens(usage)\n                cache_read_tokens = _usage_int(usage.get(\"cachedContentTokenCount\"))\n        except (json.JSONDecodeError, ValueError, KeyError, TypeError, AttributeError) as e:\n            logger.debug(\n                f\"[{request_id}] Failed to extract usage from Cloud Code response: {e}\"\n            )\n\n        uncached_input_tokens = max(0, total_input_tokens - cache_read_tokens)\n        if response.status_code == 200 and isinstance(resp_json, dict):\n            gemini_prefix_tracker.update_from_response(\n                cache_read_tokens=cache_read_tokens,\n                cache_write_tokens=max(total_input_tokens - cache_read_tokens, 0),\n                messages=optimized_messages,\n                original_messages=messages,\n            )\n\n        effective_original_tokens = (\n            max(original_tokens, total_input_tokens + tokens_saved)\n            if total_input_tokens > 0\n            else original_tokens\n        )\n        await self._record_request_outcome(\n            RequestOutcome(\n                request_id=request_id,\n                provider=\"gemini\",\n                model=model,\n                status_code=response.status_code,\n                original_tokens=effective_original_tokens,\n                optimized_tokens=total_input_tokens,\n                provider_input_tokens=provider_prompt_tokens,\n                output_tokens=output_tokens,\n                tokens_saved=tokens_saved,\n                attempted_input_tokens=total_input_tokens + tokens_saved,\n                cache_read_tokens=cache_read_tokens,\n                uncached_input_tokens=uncached_input_tokens,\n                total_latency_ms=total_latency,\n                overhead_ms=optimization_latency,\n                transforms_applied=tuple(transforms_applied),\n                num_messages=len(contents) if isinstance(contents, list) else 0,\n                tags=tags or {},\n                client=client,\n            )\n        )\n\n        response_headers = sanitize_forwarded_response_headers(response.headers)\n        response_headers[\"x-headroom-tokens-before\"] = str(original_tokens)\n        response_headers[\"x-headroom-tokens-after\"] = str(optimized_tokens)\n        response_headers[\"x-headroom-tokens-saved\"] = str(tokens_saved)\n        response_headers[\"x-headroom-model\"] = model\n        if transforms_applied:\n            from headroom.proxy.cost import header_safe_transforms\n\n            response_headers[\"x-headroom-transforms\"] = \",\".join(\n                header_safe_transforms(transforms_applied)\n            )\n        if cache_read_tokens > 0:\n            response_headers[\"x-headroom-cached\"] = \"true\"\n\n        return Response(\n            content=response_content,\n            status_code=response.status_code,\n            headers=response_headers,\n        )\n\n    async def handle_google_cloudcode_generate(\n        self,\n        request: Request,\n    ) -> Response | StreamingResponse | JSONResponse:\n        \"\"\"Handle Google Cloud Code Assist and Antigravity non-streaming generateContent requests (" + cloudCodeGeminiNonStreamMarker + ").\"\"\"\n        return await self.handle_google_cloudcode_stream(request, stream=False)\n")

	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeGeminiNonStreamMarker)) {
		return false, nil
	}
	if bytes.Contains(data, []byte("tokless:cloudcode_generate_v1")) {
		oldHop := []byte("        for _hop_key in (\n            \"connection\",\n            \"keep-alive\",\n            \"proxy-connection\",\n            \"transfer-encoding\",\n            \"upgrade\",\n            \"te\",\n        ):\n")
		newHop := []byte("        for _hop_key in (\n            \"host\",\n            \"content-length\",\n            \"connection\",\n            \"keep-alive\",\n            \"proxy-connection\",\n            \"transfer-encoding\",\n            \"upgrade\",\n            \"te\",\n        ):\n")
		patched := bytes.Replace(data, []byte("tokless:cloudcode_generate_v1"), []byte(cloudCodeGeminiNonStreamMarker), 1)
		if bytes.Count(patched, oldHop) == 1 {
			patched = bytes.Replace(patched, oldHop, newHop, 1)
		}
		return writePatchedFile(path, patched)
	}
	headOld, headNew := oldHead, newHead
	if bytes.Count(data, oldHead047) == 1 {
		headOld, headNew = oldHead047, newHead047
	}
	tailOld := oldTail
	tailNew := append(append([]byte{}, newTail...), newTailRest...)
	if bytes.Count(data, oldTail046) == 1 {
		tailOld = oldTail046
		tailNew = append(append([]byte{}, newTail046...), newTailRest...)
	}

	return applyAtomicReplacements(path, cloudCodeGeminiNonStreamMarker, []patchReplacement{
		{headOld, headNew},
		{tailOld, tailNew},
	})
}

func patchCloudCodeRouteSpecs(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeRouteSpecsMarker)) {
		return false, nil
	}

	// Ensure route_specs.py never registers handle_google_cloudcode_generate unless sibling gemini.py defines it.
	geminiPath := filepath.Join(filepath.Dir(filepath.Dir(path)), "proxy", "handlers", "gemini.py")
	geminiData, err := os.ReadFile(geminiPath)
	if err != nil || !bytes.Contains(geminiData, []byte("async def handle_google_cloudcode_generate(")) {
		return false, nil
	}

	old := []byte("CLOUDCODE_HANDLER_ROUTES: tuple[ProviderHandlerRoute, ...] = (\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1internal:streamGenerateContent\",\n        \"handle_google_cloudcode_stream\",\n    ),\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1/v1internal:streamGenerateContent\",\n        \"handle_google_cloudcode_stream\",\n    ),\n)\n")
	new := []byte("CLOUDCODE_HANDLER_ROUTES: tuple[ProviderHandlerRoute, ...] = (\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1internal:streamGenerateContent\",\n        \"handle_google_cloudcode_stream\",\n    ),\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1/v1internal:streamGenerateContent\",\n        \"handle_google_cloudcode_stream\",\n    ),\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1internal:generateContent\",\n        \"" + cloudCodeRouteSpecsMarker + "\",\n    ),\n    ProviderHandlerRoute(\n        \"POST\",\n        \"/v1/v1internal:generateContent\",\n        \"" + cloudCodeRouteSpecsMarker + "\",\n    ),\n)\n")

	if bytes.Count(data, old) != 1 {
		return false, nil
	}
	return writePatchedFile(path, bytes.Replace(data, old, new, 1))
}

func patchCloudCodeGeminiRouting(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeGeminiRoutingMarker)) {
		return false, nil
	}

	old := []byte("    def _is_cloudcode_antigravity_request(\n        self, body: dict[str, Any], headers: dict[str, str]\n    ) -> bool:\n        \"\"\"Detect Pi/OpenClaw antigravity requests routed via Cloud Code Assist.\"\"\"\n        user_agent = headers.get(\"user-agent\", \"\").lower()\n        body_user_agent = str(body.get(\"userAgent\", \"\")).lower()\n        return (\n            body.get(\"requestType\") == \"agent\"\n            or body_user_agent == \"antigravity\"\n            or user_agent.startswith(\"antigravity/\")\n        )\n\n    def _resolve_cloudcode_base_url(self, is_antigravity: bool) -> str:\n        \"\"\"Resolve upstream base URL for Pi Cloud Code Assist / Antigravity traffic.\"\"\"\n        if is_antigravity:\n            return ANTIGRAVITY_DAILY_API_URL\n        return getattr(self, \"CLOUDCODE_API_URL\", DEFAULT_CLOUDCODE_API_URL).rstrip(\"/\")\n")
	new := []byte("    def _is_cloudcode_antigravity_request(\n        self, body: dict[str, Any], headers: dict[str, str]\n    ) -> bool:\n        \"\"\"Detect Antigravity/Jetski requests routed via Cloud Code Assist (" + cloudCodeGeminiRoutingMarker + ").\"\"\"\n        user_agent = headers.get(\"user-agent\", \"\").lower()\n        api_client = headers.get(\"x-goog-api-client\", \"\").lower()\n        x_client = headers.get(\"x-client\", \"\").lower()\n        body_user_agent = str(body.get(\"userAgent\", \"\")).lower()\n        return (\n            body.get(\"requestType\") == \"agent\"\n            or \"antigravity\" in body_user_agent\n            or \"jetski\" in body_user_agent\n            or \"antigravity\" in user_agent\n            or \"jetski\" in user_agent\n            or \"antigravity\" in api_client\n            or \"jetski\" in api_client\n            or x_client == \"antigravity\"\n        )\n\n    def _resolve_cloudcode_base_url(self, is_antigravity: bool) -> str:\n        \"\"\"Resolve upstream base URL for Cloud Code Assist / Antigravity traffic.\"\"\"\n        configured = getattr(self, \"CLOUDCODE_API_URL\", DEFAULT_CLOUDCODE_API_URL).rstrip(\"/\")\n        if configured != DEFAULT_CLOUDCODE_API_URL.rstrip(\"/\"):\n            return configured\n        if is_antigravity:\n            return ANTIGRAVITY_DAILY_API_URL\n        return configured\n")

	if bytes.Count(data, old) != 1 {
		return false, nil
	}
	return writePatchedFile(path, bytes.Replace(data, old, new, 1))
}

func patchCloudCodeRuntime(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeRuntimePatchMarker)) {
		return false, nil
	}
	if bytes.Contains(data, []byte("CLOUDCODE_INTERNAL_SLASH_PREFIX")) {
		patched := bytes.Replace(
			data,
			[]byte("CLOUDCODE_INTERNAL_SLASH_PREFIX = \"v1internal/\"\n"),
			[]byte("# "+cloudCodeRuntimePatchMarker+"\nCLOUDCODE_INTERNAL_SLASH_PREFIX = \"v1internal/\"\n"),
			1,
		)
		patched = bytes.ReplaceAll(
			patched,
			[]byte("https://daily-cloudcode-pa.sandbox.googleapis.com"),
			[]byte("https://daily-cloudcode-pa.googleapis.com"),
		)
		if !bytes.Contains(patched, []byte(cloudCodeRuntimePatchMarker)) || bytes.Equal(patched, data) {
			return false, nil
		}
		return writePatchedFile(path, patched)
	}

	old := []byte("CLOUDCODE_INTERNAL_PREFIX = \"v1internal:\"\nCLOUDCODE_VERSIONED_INTERNAL_PREFIX = \"v1/v1internal:\"\n\n\ndef normalize_cloudcode_passthrough_path(path: str) -> str | None:\n    \"\"\"Return the canonical Cloud Code internal path, or ``None`` when unrelated.\"\"\"\n    clean_path = path.lstrip(\"/\")\n    if not clean_path.startswith((CLOUDCODE_INTERNAL_PREFIX, CLOUDCODE_VERSIONED_INTERNAL_PREFIX)):\n        return None\n    if clean_path.startswith(\"v1/\"):\n        clean_path = clean_path[3:]\n    return f\"/{clean_path}\"\n")
	old046 := []byte("CLOUDCODE_INTERNAL_PREFIX = \"v1internal:\"\nCLOUDCODE_VERSIONED_INTERNAL_PREFIX = \"v1/v1internal:\"\n\nANTIGRAVITY_DAILY_API_URL = \"https://daily-cloudcode-pa.sandbox.googleapis.com\"\n\n\ndef normalize_cloudcode_passthrough_path(path: str) -> str | None:\n    \"\"\"Return the canonical Cloud Code internal path, or ``None`` when unrelated.\"\"\"\n    clean_path = path.lstrip(\"/\")\n    if not clean_path.startswith((CLOUDCODE_INTERNAL_PREFIX, CLOUDCODE_VERSIONED_INTERNAL_PREFIX)):\n        return None\n    if clean_path.startswith(\"v1/\"):\n        clean_path = clean_path[3:]\n    return f\"/{clean_path}\"\n")
	new := []byte("# " + cloudCodeRuntimePatchMarker + "\nCLOUDCODE_INTERNAL_PREFIX = \"v1internal:\"\nCLOUDCODE_VERSIONED_INTERNAL_PREFIX = \"v1/v1internal:\"\nCLOUDCODE_INTERNAL_SLASH_PREFIX = \"v1internal/\"\nCLOUDCODE_VERSIONED_INTERNAL_SLASH_PREFIX = \"v1/v1internal/\"\nCLOUDCODE_RPC_PREFIX = \"google.internal.cloud.code.\"\n\n\ndef normalize_cloudcode_passthrough_path(path: str) -> str | None:\n    \"\"\"Return the canonical Cloud Code internal path, or ``None`` when unrelated.\"\"\"\n    clean_path = path.lstrip(\"/\")\n    if not clean_path.startswith(\n        (\n            CLOUDCODE_INTERNAL_PREFIX,\n            CLOUDCODE_VERSIONED_INTERNAL_PREFIX,\n            CLOUDCODE_INTERNAL_SLASH_PREFIX,\n            CLOUDCODE_VERSIONED_INTERNAL_SLASH_PREFIX,\n            CLOUDCODE_RPC_PREFIX,\n        )\n    ):\n        return None\n    if clean_path.startswith(\"v1/\"):\n        clean_path = clean_path[3:]\n    return f\"/{clean_path}\"\n")
	new046 := []byte("# " + cloudCodeRuntimePatchMarker + "\nCLOUDCODE_INTERNAL_PREFIX = \"v1internal:\"\nCLOUDCODE_VERSIONED_INTERNAL_PREFIX = \"v1/v1internal:\"\nCLOUDCODE_INTERNAL_SLASH_PREFIX = \"v1internal/\"\nCLOUDCODE_VERSIONED_INTERNAL_SLASH_PREFIX = \"v1/v1internal/\"\nCLOUDCODE_RPC_PREFIX = \"google.internal.cloud.code.\"\n\nANTIGRAVITY_DAILY_API_URL = \"https://daily-cloudcode-pa.googleapis.com\"\n\n\ndef normalize_cloudcode_passthrough_path(path: str) -> str | None:\n    \"\"\"Return the canonical Cloud Code internal path, or ``None`` when unrelated.\"\"\"\n    clean_path = path.lstrip(\"/\")\n    if not clean_path.startswith(\n        (\n            CLOUDCODE_INTERNAL_PREFIX,\n            CLOUDCODE_VERSIONED_INTERNAL_PREFIX,\n            CLOUDCODE_INTERNAL_SLASH_PREFIX,\n            CLOUDCODE_VERSIONED_INTERNAL_SLASH_PREFIX,\n            CLOUDCODE_RPC_PREFIX,\n        )\n    ):\n        return None\n    if clean_path.startswith(\"v1/\"):\n        clean_path = clean_path[3:]\n    return f\"/{clean_path}\"\n")

	if bytes.Count(data, old046) == 1 {
		return writePatchedFile(path, bytes.Replace(data, old046, new046, 1))
	}
	if bytes.Count(data, old) != 1 {
		return false, nil
	}
	return writePatchedFile(path, bytes.Replace(data, old, new, 1))
}

func patchCloudCodeProxyRoutes(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeRoutesPatchMarker)) && bytes.Contains(data, []byte("_cc_gen_stream")) {
		return false, nil
	}
	if bytes.Contains(data, []byte("tokless:cloudcode_routes_v3")) {
		patched := bytes.Replace(data, []byte("tokless:cloudcode_routes_v3"), []byte(cloudCodeRoutesPatchMarker), 1)
		patched = bytes.ReplaceAll(
			patched,
			[]byte("https://daily-cloudcode-pa.sandbox.googleapis.com"),
			[]byte("https://daily-cloudcode-pa.googleapis.com"),
		)
		patched = bytes.Replace(
			patched,
			[]byte("if not _cc_is_connect_or_grpc and _cc_path_lower == \"/v1internal:generatecontent\":"),
			[]byte("if not _cc_is_connect_or_grpc and _cc_path_lower == \"/v1internal:generatecontent\" and hasattr(proxy, \"handle_google_cloudcode_generate\"):"),
			1,
		)
		return writePatchedFile(path, patched)
	}

	oldOriginal := []byte("        normalized_cloudcode_path = normalize_cloudcode_passthrough_path(path)\n        if normalized_cloudcode_path is not None:\n            normalize_request_path(request, normalized_cloudcode_path)\n\n            return await proxy.handle_passthrough(\n                request,\n                _api_target(proxy, \"cloudcode\"),\n            )\n")
	old046 := []byte("        normalized_cloudcode_path = normalize_cloudcode_passthrough_path(path)\n        if normalized_cloudcode_path is not None:\n            normalize_request_path(request, normalized_cloudcode_path)\n\n            return await proxy.handle_passthrough(\n                request,\n                # Antigravity's non-generateContent calls (fetchAvailableModels,\n                # loadCodeAssist) land here, not in the Gemini handler, so the\n                # daily-sandbox routing has to happen at this seam too (#4957).\n                cloudcode_passthrough_target(\n                    request.headers.get(\"user-agent\"),\n                    _api_target(proxy, \"cloudcode\"),\n                ),\n            )\n")
	oldV1 := []byte("        normalized_cloudcode_path = normalize_cloudcode_passthrough_path(path)\n        if normalized_cloudcode_path is not None:\n            normalize_request_path(request, normalized_cloudcode_path)\n            _cloudcode_target = _api_target(proxy, \"cloudcode\")\n            if \"antigravity\" in request.headers.get(\"user-agent\", \"\").lower():\n                _cloudcode_target = \"https://daily-cloudcode-pa.sandbox.googleapis.com\"\n\n            return await proxy.handle_passthrough(\n                request,\n                _cloudcode_target,\n            )\n")
	oldV2 := []byte("        normalized_cloudcode_path = normalize_cloudcode_passthrough_path(path)\n        if normalized_cloudcode_path is not None:\n            normalize_request_path(request, normalized_cloudcode_path)\n            # tokless:cloudcode_routes_v2\n            _cloudcode_target = _api_target(proxy, \"cloudcode\")\n            _cc_ua = request.headers.get(\"user-agent\", \"\").lower()\n            _cc_api = request.headers.get(\"x-goog-api-client\", \"\").lower()\n            _cc_client = request.headers.get(\"x-client\", \"\").lower()\n            _cc_antigravity = (\n                \"antigravity\" in _cc_ua\n                or \"jetski\" in _cc_ua\n                or \"antigravity\" in _cc_api\n                or \"jetski\" in _cc_api\n                or _cc_client == \"antigravity\"\n                or normalized_cloudcode_path.startswith(\"/google.internal.cloud.code.\")\n            )\n            if _cc_antigravity and _cloudcode_target.rstrip(\"/\") == \"https://cloudcode-pa.googleapis.com\":\n                _cloudcode_target = \"https://daily-cloudcode-pa.sandbox.googleapis.com\"\n            _cc_stream = (\n                \":stream\" in normalized_cloudcode_path.lower()\n                or request.query_params.get(\"alt\", \"\").lower() == \"sse\"\n                or \"text/event-stream\" in request.headers.get(\"accept\", \"\").lower()\n            )\n            if _cc_stream:\n                return await proxy._handle_streaming_passthrough(\n                    request=request,\n                    base_url=_cloudcode_target,\n                    endpoint_name=\"cloudcode_stream\",\n                    provider=\"gemini\",\n                )\n\n            return await proxy.handle_passthrough(\n                request,\n                _cloudcode_target,\n                \"cloudcode_passthrough\",\n                \"gemini\",\n            )\n")
	new := []byte("        normalized_cloudcode_path = normalize_cloudcode_passthrough_path(path)\n        # " + cloudCodeRoutesPatchMarker + "\n        _cc_ct = request.headers.get(\"content-type\", \"\").lower()\n        _cc_is_connect_or_grpc = (\n            _cc_ct.startswith((\"application/connect+\", \"application/grpc\", \"application/proto\"))\n            or \"connect-protocol-version\" in request.headers\n            or request.query_params.get(\"connect\", \"\").lower() == \"v1\"\n        )\n        _cc_clean_path = path.lstrip(\"/\")\n        if normalized_cloudcode_path is None:\n            if _cc_clean_path.startswith(\"google.cloud.cloudaicompanion.\") or (\n                _cc_is_connect_or_grpc and not request.headers.get(\"x-goog-api-key\")\n            ):\n                normalized_cloudcode_path = f\"/{_cc_clean_path}\"\n        if normalized_cloudcode_path is not None:\n            normalize_request_path(request, normalized_cloudcode_path)\n            _cloudcode_target = _api_target(proxy, \"cloudcode\")\n            _cc_ua = request.headers.get(\"user-agent\", \"\").lower()\n            _cc_api = request.headers.get(\"x-goog-api-client\", \"\").lower()\n            _cc_client = request.headers.get(\"x-client\", \"\").lower()\n            _cc_antigravity = (\n                \"antigravity\" in _cc_ua\n                or \"jetski\" in _cc_ua\n                or \"antigravity\" in _cc_api\n                or \"jetski\" in _cc_api\n                or _cc_client == \"antigravity\"\n                or normalized_cloudcode_path.startswith(\"/google.internal.cloud.code.\")\n            )\n            if _cc_antigravity and _cloudcode_target.rstrip(\"/\") == \"https://cloudcode-pa.googleapis.com\":\n                _cloudcode_target = \"https://daily-cloudcode-pa.googleapis.com\"\n            _cc_path_lower = normalized_cloudcode_path.lower()\n            _cc_gen_stream = \"/v1internal:streamgeneratecontent\"\n            if not _cc_is_connect_or_grpc and _cc_path_lower == _cc_gen_stream:\n                return await proxy.handle_google_cloudcode_stream(request)\n            if not _cc_is_connect_or_grpc and _cc_path_lower == \"/v1internal:generatecontent\" and hasattr(proxy, \"handle_google_cloudcode_generate\"):\n                return await proxy.handle_google_cloudcode_generate(request)\n            _cc_accept = request.headers.get(\"accept\", \"\").lower()\n            _cc_stream = (\n                \":stream\" in _cc_path_lower\n                or \"/stream\" in _cc_path_lower\n                or request.query_params.get(\"alt\", \"\").lower() == \"sse\"\n                or \"text/event-stream\" in _cc_accept\n                or \"application/x-ndjson\" in _cc_accept\n                or _cc_ct.startswith((\"application/connect+\", \"application/grpc\"))\n            )\n            if _cc_stream:\n                return await proxy._handle_streaming_passthrough(\n                    request=request,\n                    base_url=_cloudcode_target,\n                    endpoint_name=\"cloudcode_stream\",\n                    provider=\"gemini\",\n                )\n\n            return await proxy.handle_passthrough(\n                request,\n                _cloudcode_target,\n                \"cloudcode_passthrough\",\n                \"gemini\",\n            )\n")

	var target []byte
	switch {
	case bytes.Count(data, oldOriginal) == 1:
		target = oldOriginal
	case bytes.Count(data, old046) == 1:
		target = old046
	case bytes.Count(data, oldV1) == 1:
		target = oldV1
	case bytes.Count(data, oldV2) == 1:
		target = oldV2
	default:
		return false, nil
	}
	return writePatchedFile(path, bytes.Replace(data, target, new, 1))
}

func patchCloudCodeStreamingPassthrough(path string) (bool, error) {
	hopStrip := "        headers = dict(request.headers.items())\n        for _hop_key in (\n            \"host\",\n            \"accept-encoding\",\n            \"connection\",\n            \"keep-alive\",\n            \"proxy-connection\",\n            \"transfer-encoding\",\n            \"upgrade\",\n            \"content-length\",\n        ):\n            headers.pop(_hop_key, None)\n        if headers.get(\"te\", \"\").lower() != \"trailers\":\n            headers.pop(\"te\", None)\n"

	oldPtHeaders := []byte("        headers = dict(request.headers.items())\n        headers.pop(\"host\", None)\n        headers.pop(\"accept-encoding\", None)\n        client = classify_client(headers)\n        tags = extract_tags(headers)\n        # PR-A5 (P5-49): strip internal x-headroom-* before forwarding upstream.\n")
	newPtHeaders := []byte(hopStrip + "        client = classify_client(headers)\n        tags = extract_tags(headers)\n        # PR-A5 (P5-49): strip internal x-headroom-* before forwarding upstream.\n")

	oldStreamHeaders := []byte("        headers = dict(request.headers.items())\n        headers.pop(\"host\", None)\n        headers.pop(\"accept-encoding\", None)\n        client = classify_client(headers)\n        tags = extract_tags(headers)\n        if _upstream_response is not None:\n")
	newStreamHeaders := []byte(hopStrip + "        client = classify_client(headers)\n        tags = extract_tags(headers)\n        if _upstream_response is not None:\n")

	oldGen := []byte("        async def generate():\n            try:\n                async with contextlib.aclosing(upstream_response) as response:\n                    async for chunk in response.aiter_bytes():\n                        if stream_state[\"ttfb_ms\"] is None:\n                            stream_state[\"ttfb_ms\"] = (time.time() - start_time) * 1000\n                        stream_state[\"total_bytes\"] += len(chunk)\n                        stream_state[\"sse_buffer\"].extend(chunk)\n                        if len(stream_state[\"sse_buffer\"]) > MAX_SSE_BUFFER_SIZE:\n                            tail = bytes(stream_state[\"sse_buffer\"][-MAX_SSE_BUFFER_SIZE // 2 :])\n                            stream_state[\"sse_buffer\"] = bytearray(tail)\n\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                        yield chunk\n            finally:\n                completed_normally = True\n                buf = stream_state[\"sse_buffer\"]\n                if len(buf) > 0:\n                    buf.extend(b\"\\n\\n\")\n                    # A truncated stream can end inside a multi-byte character;\n                    # the strict decoder then raises and would skip the outcome\n                    # below. Keep the usage already parsed, drop the unusable\n                    # tail, and report the stream as failed.\n                    try:\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                    except UnicodeDecodeError:\n                        completed_normally = False\n")
	newGen := []byte("        # " + cloudCodeStreamingPatchMarker + "\n        _resp_ct = upstream_response.headers.get(\"content-type\", \"\").lower()\n        _is_sse_resp = _resp_ct.startswith(\"text/event-stream\")\n\n        async def generate():\n            _stream_failed = False\n            try:\n                async with contextlib.aclosing(upstream_response) as response:\n                    async for chunk in response.aiter_bytes():\n                        if stream_state[\"ttfb_ms\"] is None:\n                            stream_state[\"ttfb_ms\"] = (time.time() - start_time) * 1000\n                        stream_state[\"total_bytes\"] += len(chunk)\n                        if _is_sse_resp:\n                            stream_state[\"sse_buffer\"].extend(chunk)\n                            if len(stream_state[\"sse_buffer\"]) > MAX_SSE_BUFFER_SIZE:\n                                tail = bytes(stream_state[\"sse_buffer\"][-MAX_SSE_BUFFER_SIZE // 2 :])\n                                stream_state[\"sse_buffer\"] = bytearray(tail)\n\n                            _absorb_usage(\n                                self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                            )\n                        yield chunk\n            except Exception:\n                _stream_failed = True\n                raise\n            finally:\n                completed_normally = not _stream_failed\n                buf = stream_state[\"sse_buffer\"]\n                if _is_sse_resp and len(buf) > 0:\n                    buf.extend(b\"\\n\\n\")\n                    # A truncated stream can end inside a multi-byte character;\n                    # the strict decoder then raises and would skip the outcome\n                    # below. Keep the usage already parsed, drop the unusable\n                    # tail, and report the stream as failed.\n                    try:\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                    except UnicodeDecodeError:\n                        completed_normally = False\n")

	oldGen047 := []byte("        async def generate():\n            try:\n                async with contextlib.aclosing(upstream_response) as response:\n                    async for chunk in response.aiter_bytes():\n                        if stream_state[\"ttfb_ms\"] is None:\n                            stream_state[\"ttfb_ms\"] = (time.time() - start_time) * 1000\n                        stream_state[\"total_bytes\"] += len(chunk)\n                        # The shared SSE buffer parser drops oversized\n                        # unterminated events instead of keeping a sliding tail.\n                        stream_state[\"sse_buffer\"].extend(chunk)\n\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                        yield chunk\n            finally:\n                completed_normally = True\n                buf = stream_state[\"sse_buffer\"]\n                if len(buf) > 0:\n                    buf.extend(b\"\\n\\n\")\n                    # A truncated stream can end inside a multi-byte character;\n                    # the strict decoder then raises and would skip the outcome\n                    # below. Keep the usage already parsed, drop the unusable\n                    # tail, and report the stream as failed.\n                    try:\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                    except UnicodeDecodeError:\n                        completed_normally = False\n")
	newGen047 := []byte("        # " + cloudCodeStreamingPatchMarker + "\n        _resp_ct = upstream_response.headers.get(\"content-type\", \"\").lower()\n        _is_sse_resp = _resp_ct.startswith(\"text/event-stream\")\n\n        async def generate():\n            _stream_failed = False\n            try:\n                async with contextlib.aclosing(upstream_response) as response:\n                    async for chunk in response.aiter_bytes():\n                        if stream_state[\"ttfb_ms\"] is None:\n                            stream_state[\"ttfb_ms\"] = (time.time() - start_time) * 1000\n                        stream_state[\"total_bytes\"] += len(chunk)\n                        if _is_sse_resp:\n                            # The shared SSE buffer parser drops oversized\n                            # unterminated events instead of keeping a sliding tail.\n                            stream_state[\"sse_buffer\"].extend(chunk)\n\n                            _absorb_usage(\n                                self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                            )\n                        yield chunk\n            except Exception:\n                _stream_failed = True\n                raise\n            finally:\n                completed_normally = not _stream_failed\n                buf = stream_state[\"sse_buffer\"]\n                if _is_sse_resp and len(buf) > 0:\n                    buf.extend(b\"\\n\\n\")\n                    # A truncated stream can end inside a multi-byte character;\n                    # the strict decoder then raises and would skip the outcome\n                    # below. Keep the usage already parsed, drop the unusable\n                    # tail, and report the stream as failed.\n                    try:\n                        _absorb_usage(\n                            self._parse_sse_usage_from_buffer(stream_state, stream_provider)\n                        )\n                    except UnicodeDecodeError:\n                        completed_normally = False\n")

	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeStreamingPatchMarker)) {
		return false, nil
	}
	genOld, genNew := oldGen, newGen
	if bytes.Count(data, oldGen047) == 1 {
		genOld, genNew = oldGen047, newGen047
	}

	return applyAtomicReplacements(path, cloudCodeStreamingPatchMarker, []patchReplacement{
		{oldPtHeaders, newPtHeaders},
		{oldStreamHeaders, newStreamHeaders},
		{genOld, genNew},
	})
}

func patchCloudCodeGeminiFRLossless(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Contains(data, []byte(cloudCodeGeminiFRLosslessMarker)) && bytes.Contains(data, []byte("_fr_correlated_v4")) {
		return false, nil
	}

	old := []byte("            if optimized_system:\n                request_payload[\"systemInstruction\"] = optimized_system\n\n        if not _decision.bypass_header_set and isinstance(tools_before, list) and tools_before:\n")
	newBlock := []byte(`        _fr_before = _fr_after = _fr_leaves = 0
        if _decision.should_compress and isinstance(contents, list):
            try:
                # _fr_smart_crush_v1
                # _fr_correlated_v4
                from headroom.transforms.lossless_compaction import compact_lossless

                try:
                    from headroom._core import minify_json as _fr_minify_json
                except Exception:
                    _fr_minify_json = None
                try:
                    from headroom.config import CCRConfig as _FRCCRConfig
                    from headroom.transforms.smart_crusher import smart_crush_tool_output as _fr_smart_crush
                    _fr_no_ccr = _FRCCRConfig(enabled=False, inject_retrieval_marker=False)
                except Exception:
                    _fr_smart_crush = None
                    _fr_no_ccr = None

                _fr_budget = 500_000
                _fr_deadline = time.monotonic() + 1.5
                _fr_skip_lossy_tools = ("read_file", "view_file", "read", "readfile")

                def _large_fr_candidates(s: str):
                    # Only use one reversible transform across the entire result.
                    from headroom.transforms import lossless_compaction as lc
                    chunks = []
                    start = 0
                    while len(s) - start > 100_000:
                        cut = s.rfind("\n", start, start + 100_000)
                        if cut < start:
                            return
                        chunks.append(s[start:cut + 1])
                        start = cut + 1
                    chunks.append(s[start:])
                    for kind, inverses in (
                        ("search", (lc.search_unheading, lc.search_dir_unheading)),
                        ("log", (lc.expand_runs,)),
                    ):
                        parts = []
                        for chunk in chunks:
                            if time.monotonic() >= _fr_deadline:
                                return
                            parts.append(compact_lossless(chunk, kind))
                        candidate = "".join(parts)
                        if candidate != s and any(time.monotonic() < _fr_deadline and undo(candidate) == s for undo in inverses):
                            yield candidate

                def _compact_fr_str(s: str, allow_lossy: bool, fr_name: str):
                    best = s
                    before = best_tokens = 0

                    def consider(candidate):
                        nonlocal best, before, best_tokens
                        if not isinstance(candidate, str) or not candidate or candidate == best or candidate == s:
                            return
                        if time.monotonic() >= _fr_deadline:
                            return
                        if not before:
                            before = best_tokens = tokenizer.count_text(s)
                        tokens = tokenizer.count_text(candidate)
                        if 0 < tokens < best_tokens:
                            best, best_tokens = candidate, tokens

                    stripped = s.lstrip()
                    if len(s) > 100_000:
                        for candidate in _large_fr_candidates(s):
                            consider(candidate)
                        return best, before, best_tokens

                    if _fr_minify_json is not None and stripped.startswith(("{", "[")):
                        try:
                            consider(_fr_minify_json(s))
                        except Exception:
                            pass
                    for kind in ("search", "diff", "log", "text"):
                        if time.monotonic() >= _fr_deadline:
                            break
                        previous = best
                        consider(compact_lossless(s, kind))
                        if previous != s and time.monotonic() < _fr_deadline:
                            consider(compact_lossless(previous, kind))
                    if _fr_smart_crush is not None and len(best) >= 240 and stripped.startswith(("{", "[")) and time.monotonic() <= _fr_deadline:
                        try:
                            _crushed, _was_mod, _ = _fr_smart_crush(
                                best,
                                ccr_config=_fr_no_ccr,
                                lossless_only=not (allow_lossy and len(best) >= 2000),
                            )
                            if _was_mod:
                                consider(_crushed)
                        except Exception:
                            pass
                    if allow_lossy and len(best) > 16_000 and fr_name.lower() not in _fr_skip_lossy_tools:
                        consider(best[:6000] + f"\n...[truncated {len(best) - 10000} chars from older turn]...\n" + best[-4000:])
                    return best, before, best_tokens

                def _walk_fr(val: Any, allow_lossy: bool = False, fr_name: str = "") -> Any:
                    nonlocal _fr_before, _fr_after, _fr_leaves, _fr_budget
                    if _fr_budget <= 0 or time.monotonic() > _fr_deadline:
                        return val
                    if isinstance(val, dict):
                        for _k, _v in val.items():
                            if _fr_budget <= 0 or time.monotonic() > _fr_deadline:
                                break
                            val[_k] = _walk_fr(_v, allow_lossy, fr_name)
                        return val
                    if isinstance(val, list):
                        for _i, _v in enumerate(val):
                            if _fr_budget <= 0 or time.monotonic() > _fr_deadline:
                                break
                            val[_i] = _walk_fr(_v, allow_lossy, fr_name)
                        return val
                    if isinstance(val, str) and 120 <= len(val) <= _fr_budget:
                        if len(val) > 100_000 and (
                            val.lstrip().startswith(("{", "[", "diff --git ", "--- ", "@@ "))
                            or "\ndiff --git " in val or "\n@@ " in val or "\n" not in val
                        ):
                            return val
                        _fr_budget -= len(val)
                        candidate, before, after = _compact_fr_str(val, allow_lossy, fr_name)
                        if after < before:
                            _fr_before += before
                            _fr_after += after
                            _fr_leaves += 1
                            return candidate
                    return val

                def _elide_dup_fr(val: Any) -> Any:
                    nonlocal _fr_before, _fr_after, _fr_leaves
                    if isinstance(val, dict):
                        for _k, _v in val.items():
                            val[_k] = _elide_dup_fr(_v)
                        return val
                    if isinstance(val, list):
                        for _i, _v in enumerate(val):
                            val[_i] = _elide_dup_fr(_v)
                        return val
                    if isinstance(val, str) and len(val) >= 240:
                        _rep = "[identical tool output repeated in a later turn]"
                        _tb = tokenizer.count_text(val)
                        _ta = tokenizer.count_text(_rep)
                        if 0 < _ta < _tb:
                            _fr_before += _tb
                            _fr_after += _ta
                            _fr_leaves += 1
                            return _rep
                    return val

                _target_contents = request_payload.get("contents")
                if not isinstance(_target_contents, list):
                    _target_contents = contents

                _frozen_msg_need = max(0, gemini_frozen_count - (1 if optimization_system_instruction else 0))
                _frozen_content_idx = 0
                if _frozen_msg_need > 0:
                    _seen_msgs = 0
                    for _ci, _ce in enumerate(_target_contents):
                        if isinstance(_ce, dict) and any(isinstance(_p.get("text"), str) for _p in self._dict_parts(_ce)):
                            _seen_msgs += 1
                        if _seen_msgs >= _frozen_msg_need:
                            _frozen_content_idx = _ci + 1
                            break
                    else:
                        _frozen_content_idx = len(_target_contents)

                _fr_last_seen: dict[tuple[str, str], tuple[int, int]] = {}
                _fr_ser_by_pos: dict[tuple[int, int], str] = {}
                for _c_idx, _c_entry in enumerate(_target_contents):
                    if _c_idx < _frozen_content_idx:
                        continue
                    if not isinstance(_c_entry, dict):
                        continue
                    _c_parts = _c_entry.get("parts")
                    if not isinstance(_c_parts, list):
                        continue
                    for _p_idx, _c_part in enumerate(_c_parts):
                        if not isinstance(_c_part, dict):
                            continue
                        _fr = _c_part.get("functionResponse")
                        if isinstance(_fr, dict) and _fr.get("response") is not None:
                            try:
                                _ser = json.dumps(_fr["response"], sort_keys=True, default=str)
                                if 240 <= len(_ser) <= 100_000:
                                    _fr_last_seen[(str(_fr.get("name", "")), _ser)] = (_c_idx, _p_idx)
                                    _fr_ser_by_pos[(_c_idx, _p_idx)] = _ser
                            except Exception:
                                pass

                for _c_idx, _c_entry in enumerate(_target_contents):
                    if _fr_budget <= 0 or time.monotonic() > _fr_deadline:
                        break
                    if _c_idx < _frozen_content_idx:
                        continue
                    if not isinstance(_c_entry, dict):
                        continue
                    _c_parts = _c_entry.get("parts")
                    if not isinstance(_c_parts, list):
                        continue
                    _allow_lossy = _c_idx < len(_target_contents) - 4
                    for _p_idx, _c_part in enumerate(_c_parts):
                        if not isinstance(_c_part, dict):
                            continue
                        _fr = _c_part.get("functionResponse")
                        if isinstance(_fr, dict) and _fr.get("response") is not None:
                            _result_lossy = _allow_lossy and not (is_antigravity and (_fr.get("id") is not None or len(_c_parts) > 1))
                            _fr_name = str(_fr.get("name", ""))
                            _dup_elided = False
                            if _result_lossy:
                                _ser = _fr_ser_by_pos.get((_c_idx, _p_idx))
                                if _ser is not None:
                                    _last = _fr_last_seen.get((_fr_name, _ser))
                                    if _last is not None and _last[0] > _c_idx:
                                        _fr["response"] = _elide_dup_fr(_fr["response"])
                                        _dup_elided = True
                            if not _dup_elided:
                                _fr["response"] = _walk_fr(_fr["response"], _result_lossy, _fr_name)
                if _fr_leaves > 0:
                    request_payload["contents"] = _target_contents
            except Exception:
                logger.debug("Cloud Code functionResponse lossless compaction skipped", exc_info=True)
        if 0 < _fr_after < _fr_before:
            original_tokens += _fr_before
            optimized_tokens += _fr_after
            transforms_applied.append("` + cloudCodeGeminiFRLosslessMarker + `")
`)

	if bytes.Contains(data, []byte(cloudCodeGeminiFRLosslessMarker)) {
		startMarker := []byte("        _fr_before = _fr_after = _fr_leaves = 0\n")
		endMarker := []byte("            transforms_applied.append(\"" + cloudCodeGeminiFRLosslessMarker + "\")\n")
		sIdx := bytes.Index(data, startMarker)
		eIdx := bytes.Index(data, endMarker)
		if sIdx < 0 || eIdx < sIdx {
			return false, nil
		}
		eEnd := eIdx + len(endMarker)
		patched := make([]byte, 0, len(data)-(eEnd-sIdx)+len(newBlock))
		patched = append(patched, data[:sIdx]...)
		patched = append(patched, newBlock...)
		patched = append(patched, data[eEnd:]...)
		return writePatchedFile(path, patched)
	}

	new := []byte("            if optimized_system:\n                request_payload[\"systemInstruction\"] = optimized_system\n\n" + string(newBlock) + "\n        if not _decision.bypass_header_set and isinstance(tools_before, list) and tools_before:\n")

	if bytes.Count(data, old) != 1 {
		return false, nil
	}
	return writePatchedFile(path, bytes.Replace(data, old, new, 1))
}
func patchCloudCodePrefixTracker(path string) (bool, error) {
	old := []byte("    # Defensive: if a transform dropped prefix messages, restore them.\n    if len(restored) < frozen:\n        return list(original_messages[:frozen]) + restored, frozen\n")
	new := []byte("    # " + cloudCodePrefixTrackerMarker + "\n    if len(restored) < len(original_messages):\n        frozen_originals = original_messages[:frozen]\n        live: list[dict[str, Any]] = []\n        frozen_idx = 0\n        for message in restored:\n            if frozen_idx < frozen and _canonicalize_for_prefix_compare(\n                message\n            ) == _canonicalize_for_prefix_compare(frozen_originals[frozen_idx]):\n                frozen_idx += 1\n                continue\n            live.append(message)\n        return list(frozen_originals) + live, frozen\n")

	return applyAtomicReplacements(path, cloudCodePrefixTrackerMarker, []patchReplacement{
		{old, new},
	})
}

func patchCloudCodeSSEUsage(path string) (bool, error) {
	old := []byte("            elif provider == \"gemini\":\n                usage_meta = _sse_dict(data.get(\"usageMetadata\"))\n                if usage_meta:\n                    usage_found[\"input_tokens\"] = usage_meta.get(\"promptTokenCount\", 0)\n                    usage_found[\"output_tokens\"] = gemini_output_tokens(usage_meta)\n                    usage_found[\"cache_read_input_tokens\"] = usage_meta.get(\n                        \"cachedContentTokenCount\", 0\n                    )\n")
	new := []byte("            elif provider == \"gemini\":\n                # " + cloudCodeSSEUsageMarker + "\n                _resp_dict = _sse_dict(data.get(\"response\"))\n                usage_meta = _sse_dict(data.get(\"usageMetadata\")) or _sse_dict(\n                    _resp_dict.get(\"usageMetadata\")\n                )\n                if usage_meta:\n                    usage_found[\"input_tokens\"] = max(\n                        usage_int(usage_found.get(\"input_tokens\")),\n                        usage_int(usage_meta.get(\"promptTokenCount\")),\n                    )\n                    usage_found[\"output_tokens\"] = max(\n                        usage_int(usage_found.get(\"output_tokens\")),\n                        gemini_output_tokens(usage_meta),\n                    )\n                    usage_found[\"cache_read_input_tokens\"] = max(\n                        usage_int(usage_found.get(\"cache_read_input_tokens\")),\n                        usage_int(\n                            usage_meta.get(\n                                \"cachedContentTokenCount\",\n                                usage_meta.get(\"cacheReadInputTokens\", 0),\n                            )\n                        ),\n                    )\n")

	return applyAtomicReplacements(path, cloudCodeSSEUsageMarker, []patchReplacement{
		{old, new},
	})
}

func applyPatchToRoots(patterns []string, label string, patchFns ...func(string) (bool, error)) bool {
	changed := false
	seen := map[string]bool{}
	for _, pattern := range patterns {
		paths, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, path := range paths {
			clean := filepath.Clean(path)
			key := clean
			if util.IsWin {
				key = strings.ToLower(clean)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			for _, fn := range patchFns {
				patched, err := fn(clean)
				if err != nil {
					util.L.Sub("headroom " + label + " patch skipped: " + err.Error())
					continue
				}
				changed = changed || patched
			}
		}
	}
	return changed
}

func applyCloudCodePatch() bool {
	if util.IsRunningInTest() && !util.HasHomeOverride() {
		return false
	}
	// gemini.py must run before route_specs.py so handle_google_cloudcode_generate exists first.
	changed := applyPatchToRoots(
		cloudCodePatchRoots(),
		"Cloud Code",
		patchCloudCodeGemini,
		patchCloudCodeGeminiRouting,
		patchCloudCodeGeminiNonStream,
		patchCloudCodeGeminiFRLossless,
	)
	changed = applyPatchToRoots(
		cloudCodePatchRootsFor("headroom", "providers", "route_specs.py"),
		"Cloud Code route specs",
		patchCloudCodeRouteSpecs,
	) || changed
	changed = applyPatchToRoots(
		cloudCodePatchRootsFor("headroom", "providers", "cloudcode", "runtime.py"),
		"Cloud Code runtime",
		patchCloudCodeRuntime,
	) || changed
	changed = applyPatchToRoots(
		cloudCodeRoutesPatchRoots(),
		"Cloud Code routes",
		patchCloudCodeProxyRoutes,
	) || changed
	changed = applyPatchToRoots(
		cloudCodePatchRootsFor("headroom", "proxy", "handlers", "openai.py"),
		"Cloud Code streaming",
		patchCloudCodeStreamingPassthrough,
	) || changed
	changed = applyPatchToRoots(
		cloudCodePatchRootsFor("headroom", "cache", "prefix_tracker.py"),
		"Prefix tracker frozen restore",
		patchCloudCodePrefixTracker,
	) || changed
	changed = applyPatchToRoots(
		cloudCodePatchRootsFor("headroom", "proxy", "handlers", "streaming.py"),
		"Cloud Code SSE usage",
		patchCloudCodeSSEUsage,
	) || changed
	return changed
}

// CloudCodePatchStatus inspects installed Headroom site-packages without mutating them
// and reports how many expected Cloud Code / Antigravity patch markers are present.
func CloudCodePatchStatus() (applied, total int) {
	applied, total, _ = CloudCodePatchReport()
	return applied, total
}

// CloudCodePatchReport inspects installed Headroom site-packages without mutating them
// and reports applied/total counts along with any missing marker names.
func CloudCodePatchReport() (applied, total int, missing []string) {
	if util.IsRunningInTest() && !util.HasHomeOverride() {
		return 0, 0, nil
	}
	dirs := cloudCodeStatusToolDirs()
	checks := []struct {
		patterns []string
		markers  []string
	}{
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "proxy", "handlers", "gemini.py"),
			markers:  []string{cloudCodePatchMarker, cloudCodeGeminiRoutingMarker, cloudCodeGeminiNonStreamMarker, "_fr_correlated_v4"},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "providers", "route_specs.py"),
			markers:  []string{cloudCodeRouteSpecsMarker},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "providers", "cloudcode", "runtime.py"),
			markers:  []string{cloudCodeRuntimePatchMarker},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "providers", "proxy_routes.py"),
			markers:  []string{cloudCodeRoutesPatchMarker},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "proxy", "handlers", "openai.py"),
			markers:  []string{cloudCodeStreamingPatchMarker},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "cache", "prefix_tracker.py"),
			markers:  []string{cloudCodePrefixTrackerMarker},
		},
		{
			patterns: cloudCodePatchRootsInDirs(dirs, "headroom", "proxy", "handlers", "streaming.py"),
			markers:  []string{cloudCodeSSEUsageMarker},
		},
	}

	for _, c := range checks {
		seen := map[string]bool{}
		for _, pattern := range c.patterns {
			paths, err := filepath.Glob(pattern)
			if err != nil {
				continue
			}
			for _, path := range paths {
				clean := filepath.Clean(path)
				key := clean
				if util.IsWin {
					key = strings.ToLower(clean)
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				data, err := os.ReadFile(clean)
				if err != nil {
					continue
				}
				for _, m := range c.markers {
					total++
					if bytes.Contains(data, []byte(m)) {
						applied++
					} else {
						missing = append(missing, m)
					}
				}
			}
		}
	}
	return applied, total, missing
}
