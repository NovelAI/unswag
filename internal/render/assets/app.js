// slopapi docs: interactive layer. index.html is complete without this
// script; this file adds collapsing, schema trees, examples, an Authorize
// dialog and Try it out. It reads openapi.json from the same directory.
(function () {
  "use strict";

  // ---- Pure helpers (no DOM). Exported for tests at the bottom. ----

  function resolve(spec, ptr) {
    if (!ptr || ptr[0] !== "#") return undefined;
    let cur = spec;
    for (const raw of ptr.slice(1).split("/").slice(1)) {
      const key = raw.replace(/~1/g, "/").replace(/~0/g, "~");
      if (cur == null) return undefined;
      cur = cur[key];
    }
    return cur;
  }

  function refName(s) {
    return s && typeof s.$ref === "string" ? s.$ref.split("/").pop() : "";
  }

  function deref(spec, s) {
    let guard = 0;
    while (s && s.$ref && guard++ < 32) s = resolve(spec, s.$ref);
    return s || {};
  }

  function types(s) {
    if (!s || s.type === undefined) return [];
    return Array.isArray(s.type) ? s.type : [s.type];
  }

  function nonNull(s) {
    const t = types(s).filter((x) => x !== "null");
    return t.length === 1 ? t[0] : "";
  }

  function isNull(s) {
    return types(s).length === 1 && types(s)[0] === "null";
  }

  // The non-null branch of anyOf [X, null], or s itself.
  function unwrap(s) {
    if (s && s.anyOf) {
      const rest = s.anyOf.filter((a) => !isNull(a));
      if (rest.length === 1) return rest[0];
    }
    return s;
  }

  function typeLabel(s) {
    if (!s) return "any";
    const n = refName(s);
    if (n) return n;
    if (s.anyOf) {
      return s.anyOf.map(typeLabel).join(" | ");
    }
    let label;
    switch (nonNull(s)) {
      case "":
        if (isNull(s)) return "null";
        label = "any";
        break;
      case "array":
        label = typeLabel(s.items) + "[]";
        break;
      case "object":
        label = s.additionalProperties ? "map[string]" + typeLabel(s.additionalProperties) : "object";
        break;
      case "string":
        label = s.contentMediaType ? "binary" : s.format ? "string(" + s.format + ")"
          : s.contentEncoding ? "string(" + s.contentEncoding + ")" : "string";
        break;
      default:
        label = nonNull(s) + (s.format ? "(" + s.format + ")" : "");
    }
    return types(s).includes("null") ? label + " | null" : label;
  }

  // The schema whose children a tree row shows: through refs, nullable
  // wrappers and arrays.
  function childTarget(spec, s) {
    s = deref(spec, unwrap(s));
    // Through nested arrays: [][]Item expands to Item's fields.
    for (let i = 0; i < 8 && nonNull(s) === "array" && s.items; i++) s = deref(spec, unwrap(s.items));
    return s;
  }

  // dict returns an object without a prototype, so keys taken from the
  // document ("__proto__", "constructor") are ordinary keys.
  function dict() {
    return Object.create(null);
  }

  function has(obj, key) {
    return Object.prototype.hasOwnProperty.call(obj, key);
  }

  // hasChildren reports whether a tree row for s can expand. depth bounds
  // the walk through nested maps, which may refer back to themselves.
  function hasChildren(spec, s, depth) {
    depth = depth || 0;
    if (depth > 8) return false;
    const t = childTarget(spec, s);
    return !!(t.properties && Object.keys(t.properties).length) ||
      !!(t.additionalProperties && (unwrap(t.additionalProperties).$ref || hasChildren(spec, t.additionalProperties, depth + 1))) ||
      !!(t.enum && t.enum.length);
  }

  function constraints(s) {
    const parts = [];
    if (s.enum) parts.push("one of " + s.enum.map((v) => JSON.stringify(v)).join(" "));
    if (s.default !== undefined) parts.push("default " + JSON.stringify(s.default));
    if (s.examples) s.examples.forEach((e) => parts.push("example " + JSON.stringify(e)));
    [["minimum", "min"], ["maximum", "max"], ["minLength", "min length"], ["maxLength", "max length"],
      ["minItems", "min items"], ["maxItems", "max items"]].forEach(([k, n]) => {
      if (s[k] !== undefined) parts.push(n + " " + s[k]);
    });
    return parts.join(" · ");
  }

  // example builds a plausible value for a schema. seen breaks reference
  // cycles: a schema already being built becomes null.
  function example(spec, s, seen) {
    seen = seen || [];
    if (!s) return null;
    // Keywords next to a $ref (examples, default) override the component.
    if (s.examples && s.examples.length) return s.examples[0];
    if (s.default !== undefined) return s.default;
    if (s.$ref) {
      if (seen.includes(s.$ref)) return null;
      return example(spec, resolve(spec, s.$ref), seen.concat(s.$ref));
    }
    if (s.enum && s.enum.length) return s.enum[0];
    if (s.anyOf) {
      const branch = s.anyOf.find((a) => !isNull(a));
      return branch ? example(spec, branch, seen) : null;
    }
    switch (nonNull(s)) {
      case "string":
        if (s.contentMediaType || s.contentEncoding === "base64") return "";
        return { "date-time": "2026-01-01T00:00:00Z", date: "2026-01-01", uuid: "00000000-0000-0000-0000-000000000000",
          email: "user@example.com", uri: "https://example.com" }[s.format] || "string";
      case "integer":
      case "number":
        return s.minimum !== undefined ? s.minimum : 0;
      case "boolean":
        return true;
      case "array":
        return s.items ? [example(spec, s.items, seen)] : [];
      case "object": {
        const out = dict();
        if (s.properties) for (const k of Object.keys(s.properties)) out[k] = example(spec, s.properties[k], seen);
        else if (s.additionalProperties) out.key = example(spec, s.additionalProperties, seen);
        return out;
      }
    }
    return {};
  }

  function isJSONMedia(m) {
    return m === "application/json" || /\+json$/.test(m);
  }

  // buildRequest turns form values into a request description.
  // values: {params: {index: string}, body: string|URLSearchParams|FormData|Blob|null,
  //          bodyMedia, accept, auth: {scheme: value}}.
  function buildRequest(spec, op, path, method, base, values) {
    const errors = [];
    let url = path;
    const query = new URLSearchParams();
    const headers = dict();
    const cookies = [];
    (op.parameters || []).forEach((p, i) => {
      const raw = values.params[i];
      const v = raw === undefined ? "" : String(raw).trim();
      if (v === "") {
        if (p.required) errors.push("missing required " + p.in + " parameter " + p.name);
        return;
      }
      const s = deref(spec, unwrap(p.schema));
      const list = nonNull(s) === "array" ? v.split(",").map((x) => x.trim()).filter(Boolean) : [v];
      // Arrays in a path use simple style, a,b,c, as the Go client does.
      if (p.in === "path") url = url.split("{" + p.name + "}").join(list.map(encodeURIComponent).join(","));
      else if (p.in === "query" && nonNull(s) === "object") {
        // A map is exploded: each key is its own query parameter.
        let m;
        try {
          m = JSON.parse(v);
        } catch (e) {
          errors.push("query parameter " + p.name + " must be a JSON object: " + e.message);
          return;
        }
        if (!m || typeof m !== "object" || Array.isArray(m)) {
          errors.push("query parameter " + p.name + " must be a JSON object");
          return;
        }
        for (const k of Object.keys(m)) query.append(k, String(m[k]));
      } else if (p.in === "query" && p.explode === false) query.append(p.name, list.join(","));
      else if (p.in === "query") list.forEach((x) => query.append(p.name, x));
      else if (p.in === "header") headers[p.name] = list.join(",");
      // One cookie per element, as the Go client sends them.
      else if (p.in === "cookie") list.forEach((x) => cookies.push(p.name + "=" + x));
    });
    if (values.accept) headers.Accept = values.accept;
    const auth = applyAuth(spec, op, values.auth || {}, headers, query, cookies);
    let body = null;
    if (op.requestBody && values.body !== null && values.body !== undefined && values.body !== "") {
      body = values.body;
      if (typeof body === "string" && isJSONMedia(values.bodyMedia)) {
        try {
          JSON.parse(body);
        } catch (e) {
          errors.push("request body is not valid JSON: " + e.message);
        }
      }
      if (values.bodyMedia !== "multipart/form-data") headers["Content-Type"] = values.bodyMedia;
    } else if (op.requestBody && op.requestBody.required) {
      errors.push("missing required request body");
    }
    const qs = query.toString();
    const full = base.replace(/\/+$/, "") + url + (qs ? "?" + qs : "");
    // Browsers do not let a page set the Cookie header, so cookies are kept
    // apart: the curl command includes them and the page reports them as
    // not sent.
    return { url: full, method: method.toUpperCase(), headers, cookies, body, errors, auth };
  }

  // applyAuth adds credentials for the first security requirement that the
  // stored values satisfy. It returns the names of the schemes it used.
  function applyAuth(spec, op, auth, headers, query, cookies) {
    // An operation without its own list inherits the document's; [] means
    // no credentials.
    const reqs = op.security || spec.security || [];
    const schemes = (spec.components && spec.components.securitySchemes) || {};
    // Prefer a requirement the page can send: cookies are only shown in curl.
    const ordered = reqs.filter((r) => !needsCookie(spec, r)).concat(reqs.filter((r) => needsCookie(spec, r)));
    for (const req of ordered) {
      const names = Object.keys(req);
      if (!names.every((n) => has(auth, n) && auth[n])) continue;
      for (const n of names) {
        const s = schemes[n] || {};
        const v = auth[n];
        if (s.type === "apiKey" && s.in === "header") headers[s.name] = v;
        else if (s.type === "apiKey" && s.in === "query") query.append(s.name, v);
        else if (s.type === "apiKey" && s.in === "cookie") cookies.push(s.name + "=" + v);
        else if (s.type === "http" && s.scheme === "bearer") headers.Authorization = /^bearer /i.test(v) ? v : "Bearer " + v;
        else if (s.type === "http" && s.scheme === "basic") headers.Authorization = "Basic " + base64(v);
      }
      return names;
    }
    return [];
  }

  // base64 encodes UTF-8 text; btoa alone rejects characters above U+00FF.
  function base64(text) {
    let bin = "";
    for (const byte of new TextEncoder().encode(text)) bin += String.fromCharCode(byte);
    return btoa(bin);
  }

  function shellQuote(s) {
    return "'" + String(s).replace(/'/g, "'\\''") + "'";
  }

  function curl(req, formFields) {
    const parts = ["curl", "-X", req.method, shellQuote(req.url)];
    for (const [k, v] of Object.entries(req.headers)) parts.push("-H", shellQuote(k + ": " + v));
    if (req.cookies && req.cookies.length) parts.push("-b", shellQuote(req.cookies.join("; ")));
    if (formFields) {
      // --form-string sends a value starting with @ or < as text, not a file.
      for (const [k, v] of formFields) {
        if (typeof v === "string") parts.push("--form-string", shellQuote(k + "=" + v));
        else parts.push("-F", shellQuote(k + "=@file"));
      }
    } else if (typeof req.body === "string") {
      parts.push("--data-raw", shellQuote(req.body));
    } else if (req.body instanceof URLSearchParams) {
      parts.push("--data-raw", shellQuote(req.body.toString()));
    } else if (req.body) {
      parts.push("--data-binary", "@file");
    }
    return parts.join(" ");
  }

  // needsCookie reports whether a security requirement needs a cookie,
  // which a page cannot send.
  function needsCookie(spec, req) {
    const schemes = (spec.components && spec.components.securitySchemes) || {};
    return Object.keys(req).some((n) => schemes[n] && schemes[n].type === "apiKey" && schemes[n].in === "cookie");
  }

  const lib = { resolve, deref, typeLabel, example, buildRequest, curl, hasChildren, unwrap, nonNull, needsCookie };
  if (typeof document === "undefined") {
    if (typeof module !== "undefined") module.exports = lib;
    return;
  }

  // ---- DOM ----

  // If setup fails, drop the "js" class so the static page stays readable.
  try {
    main();
  } catch (e) {
    document.documentElement.classList.remove("js");
    throw e;
  }

  function main() {

    const $ = (sel, el) => (el || document).querySelector(sel);
    const $$ = (sel, el) => Array.from((el || document).querySelectorAll(sel));
    function h(tag, attrs, ...kids) {
      const el = document.createElement(tag);
      for (const [k, v] of Object.entries(attrs || {})) {
        if (v === null || v === undefined || v === false) continue;
        if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
        else if (k === "class") el.className = v;
        else el.setAttribute(k, v === true ? "" : v);
      }
      for (const kid of kids.flat()) {
        if (kid === null || kid === undefined || kid === false) continue;
        el.append(kid instanceof Node ? kid : String(kid));
      }
      return el;
    }

    const KEY = "slopapi:" + location.pathname;
    const store = {
      get(k, d) {
        try {
          const v = sessionStorage.getItem(KEY + ":" + k);
          return v === null ? d : JSON.parse(v);
        } catch (e) {
          return d;
        }
      },
      set(k, v) {
        try {
          sessionStorage.setItem(KEY + ":" + k, JSON.stringify(v));
        } catch (e) { /* storage unavailable */ }
      },
    };

    let spec = null;
    const ops = $$("article.op, article.model");

    // Collapsing.
    function setOpen(op, open, record) {
      op.classList.toggle("open", open);
      $(".op-head", op).setAttribute("aria-expanded", String(open));
      if (open) {
        enhance(op);
        const tag = op.closest(".tag");
        if (tag) tag.classList.remove("closed");
        if (record) history.replaceState(null, "", "#" + op.id);
      }
    }
    ops.forEach((op) => {
      const head = $(".op-head", op);
      head.setAttribute("role", "button");
      head.setAttribute("tabindex", "0");
      head.setAttribute("aria-expanded", "false");
      const toggle = (e) => {
        if (e.target.closest("a")) return;
        setOpen(op, !op.classList.contains("open"), true);
      };
      head.addEventListener("click", toggle);
      head.addEventListener("keydown", (e) => {
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          toggle(e);
        }
      });
    });
    $$(".tag-head").forEach((head) => {
      head.addEventListener("click", (e) => {
        e.preventDefault();
        head.parentElement.classList.toggle("closed");
      });
    });

    function openHash() {
      let id;
      try {
        id = decodeURIComponent(location.hash.slice(1));
      } catch (e) {
        return; // a malformed hash such as "#%"
      }
      const el = id && document.getElementById(id);
      if (!el) return;
      if (el.matches("article.op, article.model")) setOpen(el, true, false);
      if (el.matches(".tag")) el.classList.remove("closed");
      el.scrollIntoView({ block: "start" });
    }
    window.addEventListener("hashchange", openHash);

    // Controls.
    const controls = $(".controls");
    controls.hidden = false;
    const filter = $("#filter");
    filter.addEventListener("input", () => {
      const q = filter.value.trim().toLowerCase();
      ops.forEach((op) => {
        const text = (op.dataset.method || "") + " " + $(".op-head", op).textContent + " " + op.id;
        op.hidden = q !== "" && !text.toLowerCase().includes(q);
      });
      $$("section.tag").forEach((sec) => {
        sec.hidden = q !== "" && !$("article:not([hidden])", sec);
        if (q !== "") sec.classList.remove("closed");
      });
    });
    document.addEventListener("keydown", (e) => {
      if (e.key === "/" && !/^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement.tagName)) {
        e.preventDefault();
        filter.focus();
      }
    });
    $("#expand-all").addEventListener("click", () => ops.forEach((op) => !op.hidden && op.matches(".op") && setOpen(op, true, false)));
    $("#collapse-all").addEventListener("click", () => ops.forEach((op) => setOpen(op, false, false)));

    const desc = $(".info .desc");
    if (desc && desc.scrollHeight > 480) {
      desc.classList.add("clamped");
      const more = h("button", { type: "button", class: "more" }, "Show more");
      more.addEventListener("click", () => {
        more.textContent = desc.classList.toggle("clamped") ? "Show more" : "Show less";
      });
      desc.after(more);
    }

    const baseInput = $("#base-url");

    // Schema trees.
    function row(key, s, required) {
      const can = hasChildren(spec, s);
      const target = childTarget(spec, s);
      const r = h("div", { class: "row" + (can ? " can" : "") },
        h("span", { class: "caret" }, can ? "▸" : ""),
        key !== null ? h("span", { class: "k" }, key, required ? h("span", { class: "req" }, "*") : null) : null,
        h("span", { class: "t" + (refName(unwrap(s)) || refName(unwrap(s).items || {}) ? " ref" : "") }, typeLabel(s)),
        h("span", { class: "c" }, constraints(unwrap(s)) || (target !== unwrap(s) ? constraints(target) : "")),
        h("span", { class: "d" }, firstLine((unwrap(s) || {}).description || (s.description || ""))));
      const wrap = h("div", null, r);
      if (can) {
        let kids = null;
        r.addEventListener("click", () => {
          if (!kids) {
            kids = h("div", { class: "kids" }, rows(target));
            wrap.append(kids);
          } else {
            kids.hidden = !kids.hidden;
          }
          $(".caret", r).textContent = kids.hidden ? "▸" : "▾";
        });
      }
      return wrap;
    }

    function rows(s) {
      s = deref(spec, s);
      const out = [];
      if (s.properties) {
        for (const k of Object.keys(s.properties)) out.push(row(k, s.properties[k], (s.required || []).includes(k)));
      } else if (s.additionalProperties) {
        out.push(row("[key]", s.additionalProperties, false));
      } else if (s.enum) {
        out.push(h("div", { class: "row" }, h("span", { class: "caret" }), h("span", { class: "c" }, "one of " + s.enum.map((v) => JSON.stringify(v)).join(" "))));
      }
      return out;
    }

    function firstLine(s) {
      return String(s || "").split("\n")[0];
    }

    function schemaView(s) {
      const top = deref(spec, unwrap(s));
      const name = typeLabel(s);
      const tree = h("div", { class: "tree sv-pane" });
      if (nonNull(top) === "array") tree.append(row(null, s, false));
      else if (top.properties || top.additionalProperties || top.enum) tree.append(...rows(top));
      else tree.append(row(null, s, false));
      const ex = h("pre", { class: "example sv-pane", hidden: true }, JSON.stringify(example(spec, s), null, 2));
      const tSchema = h("button", { type: "button", class: "on" }, "Schema");
      const tExample = h("button", { type: "button" }, "Example");
      tSchema.addEventListener("click", () => {
        tree.hidden = false; ex.hidden = true; tSchema.classList.add("on"); tExample.classList.remove("on");
      });
      tExample.addEventListener("click", () => {
        tree.hidden = true; ex.hidden = false; tExample.classList.add("on"); tSchema.classList.remove("on");
      });
      const head = h("div", { class: "sv-head" }, h("div", { class: "tabs", role: "tablist" }, tSchema, tExample),
        h("span", { class: "sv-type" }, name));
      return [h("div", { class: "schema-view" }, head, tree, ex)];
    }

    function enhance(op) {
      if (!spec || op.dataset.enhanced) return;
      op.dataset.enhanced = "1";
      $$(".schema[data-schema]", op).forEach((el) => {
        const s = resolve(spec, el.dataset.schema);
        if (s) el.replaceChildren(...schemaView(s));
      });
      if (op.matches(".op")) tryIt(op);
    }

    // Try it out.
    function tryIt(op) {
      const def = resolve(spec, op.dataset.pointer);
      if (!def) return;
      const slot = $(".try", op);
      const btn = h("button", { type: "button", class: "try-toggle" }, "Try it out");
      const bar = h("div", { class: "try-bar" }, btn);
      let form = null;
      btn.addEventListener("click", () => {
        if (!form) {
          form = tryForm(op, def);
          slot.append(form);
        } else {
          form.hidden = !form.hidden;
        }
        btn.textContent = form.hidden ? "Try it out" : "Cancel";
      });
      slot.append(bar);
    }

    function paramInput(p, i) {
      const s = deref(spec, unwrap(p.schema));
      const ex = example(spec, p.schema);
      let input;
      if (s.enum || nonNull(s) === "boolean") {
        const opts = s.enum || [true, false];
        input = h("select", { "data-param": i }, p.required ? null : h("option", { value: "" }, ""),
          opts.map((v) => h("option", { value: String(v) }, String(v))));
        if (p.required) input.value = String(opts[0]);
      } else {
        const val = s.default !== undefined ? String(s.default) : "";
        input = h("input", { type: "text", "data-param": i, value: val,
          placeholder: nonNull(s) === "array" ? "comma-separated" : (ex === null ? "" : typeof ex === "object" ? JSON.stringify(ex) : String(ex)) });
      }
      return h("div", { class: "field" },
        h("label", null, p.name, p.required ? h("span", { class: "req" }, "*") : null, " ", h("small", null, p.in + " " + typeLabel(p.schema))),
        input);
    }

    function successMedia(def) {
      const out = [];
      for (const [code, r] of Object.entries(def.responses || {})) {
        if (!/^2/.test(code)) continue;
        for (const m of Object.keys(r.content || {})) if (!out.includes(m)) out.push(m);
      }
      out.sort((a, b) => (isJSONMedia(b) ? 1 : 0) - (isJSONMedia(a) ? 1 : 0));
      return out;
    }

    function tryForm(op, def) {
      const fields = h("div", null, (def.parameters || []).map(paramInput));
      let bodyBox = null;
      let mediaSel = null;
      if (def.requestBody) {
        const medias = Object.keys(def.requestBody.content || {});
        mediaSel = h("select", { class: "body-media" }, medias.map((m) => h("option", { value: m }, m)));
        bodyBox = h("div", { class: "body" });
        const draw = () => bodyBox.replaceChildren(bodyEditor(def.requestBody.content[mediaSel.value], mediaSel.value));
        mediaSel.addEventListener("change", draw);
        draw();
        fields.append(h("div", { class: "field" }, h("label", null, "body", def.requestBody.required ? h("span", { class: "req" }, "*") : null), mediaSel), bodyBox);
      }
      const accepts = successMedia(def);
      let acceptSel = null;
      if (accepts.length > 1) {
        acceptSel = h("select", { class: "accept" }, accepts.map((m) => h("option", { value: m }, m)));
        fields.append(h("div", { class: "field" }, h("label", null, "Accept"), acceptSel));
      }
      const result = h("div", { class: "result" });
      const exec = h("button", { type: "button", class: "primary execute" }, "Execute");
      const clear = h("button", { type: "button" }, "Clear");
      clear.addEventListener("click", () => result.replaceChildren());
      exec.addEventListener("click", () => execute(op, def, fields, mediaSel, acceptSel ? acceptSel.value : accepts[0], result));
      return h("div", { class: "try-form" }, fields, h("div", { class: "actions" }, exec, clear), result);
    }

    function bodyEditor(media, mediaType) {
      const s = media && media.schema;
      if (isJSONMedia(mediaType)) {
        return h("textarea", { class: "body-json", spellcheck: "false" }, JSON.stringify(example(spec, s), null, 2));
      }
      if (mediaType === "application/x-www-form-urlencoded" || mediaType === "multipart/form-data") {
        const t = deref(spec, s);
        return h("div", { class: "form-fields" }, Object.keys(t.properties || {}).map((k) => {
          const ps = deref(spec, unwrap(t.properties[k]));
          // An array field repeats: several files, or comma-separated text.
          const arr = nonNull(ps) === "array";
          const el = arr ? deref(spec, unwrap(ps.items || {})) : ps;
          // A file is raw bytes (contentMediaType); base64 text is typed.
          const file = el.contentMediaType && !el.contentEncoding;
          const enc = ((media && media.encoding) || {})[k];
          const attrs = { type: file ? "file" : "text", "data-form": k };
          if (enc && enc.explode === false) attrs["data-csv"] = "";
          if (arr && file) attrs.multiple = "";
          if (arr && !file) { attrs["data-array"] = ""; attrs.placeholder = "a, b, c"; }
          return h("div", { class: "field" },
            h("label", null, k, (t.required || []).includes(k) ? h("span", { class: "req" }, "*") : null, " ", h("small", null, typeLabel(t.properties[k]))),
            h("input", attrs));
        }));
      }
      const t = deref(spec, s);
      if (t.contentMediaType || t.contentEncoding) return h("input", { type: "file", class: "body-file" });
      return h("textarea", { class: "body-text", spellcheck: "false" });
    }

    function collectBody(fields, mediaSel) {
      if (!mediaSel) return { body: null, media: "", formFields: null };
      const media = mediaSel.value;
      const json = $(".body-json", fields);
      if (json) return { body: json.value, media, formFields: null };
      const formInputs = $$("[data-form]", fields);
      if (formInputs.length) {
        // Each value of an array field is its own form field, as the Go
        // client sends it.
        const list = [];
        formInputs.forEach((inp) => {
          const k = inp.dataset.form;
          if (inp.type === "file") for (const f of inp.files) list.push([k, f]);
          else if (inp.hasAttribute("data-csv")) { if (inp.value.trim() !== "") list.push([k, inp.value.split(",").map((x) => x.trim()).filter(Boolean).join(",")]); }
          else if (inp.hasAttribute("data-array")) inp.value.split(",").map((x) => x.trim()).filter(Boolean).forEach((x) => list.push([k, x]));
          else if (inp.value !== "") list.push([k, inp.value]);
        });
        if (media === "multipart/form-data") {
          const fd = new FormData();
          for (const [k, v] of list) fd.append(k, v);
          return { body: list.length ? fd : null, media, formFields: list };
        }
        const usp = new URLSearchParams();
        for (const [k, v] of list) if (typeof v === "string") usp.append(k, v);
        return { body: usp.toString() ? usp : null, media, formFields: null };
      }
      const file = $(".body-file", fields);
      if (file) return { body: file.files[0] || null, media, formFields: null };
      const text = $(".body-text", fields);
      return { body: text ? text.value : null, media, formFields: null };
    }

    async function execute(op, def, fields, mediaSel, accept, result) {
      const params = {};
      $$("[data-param]", fields).forEach((el) => { params[el.dataset.param] = el.value; });
      const b = collectBody(fields, mediaSel);
      const req = buildRequest(spec, def, op.dataset.path, op.dataset.method, baseInput.value,
        { params, body: b.body, bodyMedia: b.media, accept, auth: store.get("auth", {}) });
      result.replaceChildren();
      if (req.errors.length) {
        result.append(h("p", { class: "note error" }, req.errors.join("; ")));
        return;
      }
      const cmd = curl(req, b.formFields);
      if (req.cookies.length) {
        result.append(h("p", { class: "note" }, "Not sent: " + req.cookies.map((c) => c.split("=")[0]).join(", ") +
          ". Browsers do not let a page set cookies on a request; the curl command below includes them."));
      }
      result.append(h("h5", null, "curl", copyButton(cmd)), h("pre", { class: "curl" }, cmd),
        h("h5", null, "Request URL"), h("pre", null, req.url));
      const t0 = performance.now();
      let resp;
      try {
        resp = await fetch(req.url, { method: req.method, headers: req.headers, body: req.body, credentials: "same-origin" });
      } catch (e) {
        result.append(h("p", { class: "note error" }, "Request failed: " + e.message + ". Check the base URL; a different origin must allow CORS."));
        return;
      }
      const ms = Math.round(performance.now() - t0);
      const ctype = resp.headers.get("content-type") || "";
      const headerText = Array.from(resp.headers.entries()).map(([k, v]) => k + ": " + v).join("\n");
      result.append(h("h5", null, "Response ", h("span", { class: "status " + (resp.ok ? "s2xx" : resp.status >= 500 ? "s5xx" : "s4xx") },
        resp.status + " " + resp.statusText), h("span", { class: "note" }, ms + " ms")));
      if (/json|^text\/|xml/.test(ctype) || ctype === "") {
        let text = await resp.text();
        if (/json/.test(ctype)) {
          try { text = JSON.stringify(JSON.parse(text), null, 2); } catch (e) { /* keep raw */ }
        }
        result.append(h("pre", { class: "response-body" }, text), h("div", null, copyButton(text)));
      } else {
        const blob = await resp.blob();
        const url = URL.createObjectURL(blob);
        if (/^image\//.test(ctype)) result.append(h("img", { src: url, alt: "response image" }));
        result.append(h("p", { class: "response-body" }, ctype + ", " + blob.size + " bytes. ",
          h("a", { href: url, download: "response" }, "Download")));
      }
      result.append(h("h5", null, "Response headers"), h("pre", null, headerText));
    }

    function copyButton(text) {
      const b = h("button", { type: "button", class: "copy" }, "Copy");
      b.addEventListener("click", () => {
        navigator.clipboard.writeText(text).then(() => { b.textContent = "Copied"; setTimeout(() => (b.textContent = "Copy"), 1200); });
      });
      return b;
    }

    // Authorize dialog.
    function updateAuthState() {
      const auth = store.get("auth", {});
      const btn = $("#authorize");
      if (btn) btn.classList.toggle("on", Object.keys(auth).length > 0);
      $$("article.op").forEach((op) => {
        const def = resolve(spec, op.dataset.pointer) || {};
        const reqs = def.security || spec.security || [];
        const lock = $(".needs-auth", op);
        if (lock) lock.classList.toggle("ok", reqs.some((r) => !needsCookie(spec, r) && Object.keys(r).every((n) => has(auth, n) && auth[n])));
      });
    }

    function authorizeDialog() {
      const schemes = (spec.components && spec.components.securitySchemes) || {};
      const auth = store.get("auth", {});
      const inputs = dict();
      const dlg = h("dialog", { class: "auth-dialog" }, h("h3", null, "Authorize"),
        Object.entries(schemes).map(([name, s]) => {
          const hint = s.type === "apiKey" && s.in === "cookie" ? "cookie " + s.name + ", only in the curl command (browsers do not let pages set cookies)"
            : s.type === "apiKey" ? "API key, sent in " + s.in + " " + s.name
            : s.scheme === "basic" ? "user:password" : "token, sent as Authorization: Bearer";
          inputs[name] = h("input", { type: "password", autocomplete: "off", value: (has(auth, name) && auth[name]) || "", "data-scheme": name, placeholder: hint });
          return h("div", { class: "scheme" }, h("label", null, h("strong", null, name), " ", h("span", { class: "note" }, hint)),
            s.description ? h("p", { class: "note" }, s.description) : null, inputs[name]);
        }),
        h("p", { class: "note" }, "Kept in this tab's sessionStorage only."));
      const save = h("button", { type: "button", class: "primary" }, "Save");
      const logout = h("button", { type: "button" }, "Log out");
      const close = h("button", { type: "button" }, "Close");
      save.addEventListener("click", () => {
        const next = dict();
        for (const [n, inp] of Object.entries(inputs)) if (inp.value) next[n] = inp.value;
        store.set("auth", next);
        updateAuthState();
        dlg.close();
      });
      logout.addEventListener("click", () => {
        store.set("auth", {});
        Object.values(inputs).forEach((i) => (i.value = ""));
        updateAuthState();
      });
      close.addEventListener("click", () => dlg.close());
      dlg.append(h("div", { class: "actions" }, logout, close, save));
      dlg.addEventListener("close", () => dlg.remove());
      document.body.append(dlg);
      dlg.showModal();
    }

    fetch("openapi.json")
      .then((r) => {
        if (!r.ok) throw new Error(r.status + " " + r.statusText);
        return r.json();
      })
      .then((s) => {
        spec = s;
        const server = (spec.servers && spec.servers[0] && spec.servers[0].url) || "/";
        baseInput.value = store.get("base", new URL(server, location.href).href.replace(/\/$/, ""));
        baseInput.addEventListener("change", () => store.set("base", baseInput.value));
        const authBtn = $("#authorize");
        if (authBtn) authBtn.addEventListener("click", authorizeDialog);
        updateAuthState();
        $$("article.open").forEach(enhance);
        document.documentElement.classList.add("ready");
      })
      .catch((e) => {
        controls.append(h("span", { class: "note" }, "Schema trees and Try it out need openapi.json (" + e.message + ")."));
      });

    openHash();
  }
})();
