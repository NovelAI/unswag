// Tests for the browser-independent part of app.js, run by `node --test`
// against the petstore golden document.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const lib = require("./app.js");

const spec = JSON.parse(fs.readFileSync(path.join(__dirname, "../../../testdata/projects/petstore/want/docs/openapi.json"), "utf8"));
const op = (p, m) => spec.paths[p][m];

test("schema helpers follow pointers, refs, nullable wrappers and arrays", () => {
  const pet = lib.resolve(spec, "#/paths/~1pets~1{id}/get/responses/200/content/application~1json/schema");
  assert.equal(pet.$ref, "#/components/schemas/models.Pet");
  const props = lib.deref(spec, pet).properties;
  assert.equal(lib.typeLabel(props.owner), "models.Owner | null");
  assert.equal(lib.typeLabel(props.nickname), "string | null");
  assert.equal(lib.typeLabel(props.tags), "string[]");
  assert.equal(lib.typeLabel(props.attributes), "map[string]string");
  assert.equal(lib.typeLabel(props.createdAt), "string(date-time)");
  assert.ok(lib.hasChildren(spec, props.owner), "nullable ref expands");
  assert.ok(lib.hasChildren(spec, props.species), "enum expands to its values");
  assert.ok(!lib.hasChildren(spec, props.name));
});

test("examples use examples, enums and formats, and stop at cycles", () => {
  const ex = lib.example(spec, { $ref: "#/components/schemas/models.Pet" });
  assert.equal(ex.name, "Rex");
  assert.equal(ex.species, "dog");
  assert.equal(ex.status, 1);
  assert.equal(ex.createdAt, "2026-01-01T00:00:00Z");
  assert.equal(ex.parent, null, "the recursive parent field");
  assert.deepEqual(ex.tags, ["string"]);
  assert.equal(ex.owner.email, "user@example.com");
});

test("buildRequest fills path, query arrays, headers, Accept and auth", () => {
  const list = op("/pets", "get");
  const idx = (n) => list.parameters.findIndex((p) => p.name === n);
  const req = lib.buildRequest(spec, list, "/pets", "get", "http://h:1/api/", {
    params: { [idx("species")]: "dog", [idx("tag")]: "a, b", [idx("limit")]: "", [idx("X-Request-ID")]: "r1" },
    accept: "application/json",
    auth: { ApiKeyAuth: "Bearer t" },
  });
  assert.deepEqual(req.errors, []);
  assert.equal(req.url, "http://h:1/api/pets?species=dog&tag=a&tag=b");
  assert.deepEqual({ ...req.headers }, { "X-Request-ID": "r1", Accept: "application/json", Authorization: "Bearer t" });
  assert.deepEqual(req.auth, ["ApiKeyAuth"]);

  const get = op("/pets/{id}", "get");
  assert.equal(lib.buildRequest(spec, get, "/pets/{id}", "get", "", { params: { 0: "a b/c" } }).url, "/pets/a%20b%2Fc");
  assert.deepEqual(lib.buildRequest(spec, get, "/pets/{id}", "get", "", { params: {} }).errors, ["missing required path parameter id"]);
  const noAuth = lib.buildRequest(spec, get, "/pets/{id}", "get", "", { params: { 0: "1" }, auth: {} });
  assert.equal(noAuth.headers.Authorization, undefined);
});

test("buildRequest checks JSON bodies and curl quotes shell input", () => {
  const create = op("/pets", "post");
  const bad = lib.buildRequest(spec, create, "/pets", "post", "", { params: {}, body: "{nope", bodyMedia: "application/json" });
  assert.match(bad.errors[0], /not valid JSON/);
  const missing = lib.buildRequest(spec, create, "/pets", "post", "", { params: {}, body: "", bodyMedia: "application/json" });
  assert.deepEqual(missing.errors, ["missing required request body"]);
  const ok = lib.buildRequest(spec, create, "/pets", "post", "http://h", { params: {}, body: '{"name":"it\'s"}', bodyMedia: "application/json" });
  assert.equal(lib.curl(ok), `curl -X POST 'http://h/pets' -H 'Content-Type: application/json' --data-raw '{"name":"it'\\''s"}'`);
});

test("cookies stay out of fetch headers and go to curl; basic auth is UTF-8", () => {
  const spec2 = {
    components: { securitySchemes: { S: { type: "apiKey", in: "cookie", name: "session" }, B: { type: "http", scheme: "basic" } } },
    paths: {},
  };
  const op2 = { parameters: [{ name: "pref", in: "cookie", schema: { type: "string" } }], security: [{ S: [] }] };
  const req = lib.buildRequest(spec2, op2, "/x", "get", "http://h", { params: { 0: "a/b" }, auth: { S: "tok" } });
  assert.equal(req.headers.Cookie, undefined);
  assert.deepEqual(req.cookies, ["pref=a/b", "session=tok"]);
  assert.match(lib.curl(req), / -b 'pref=a\/b; session=tok'$/);
  assert.ok(lib.needsCookie(spec2, { S: [] }));
  const basic = lib.buildRequest(spec2, { security: [{ B: [] }] }, "/x", "get", "", { params: {}, auth: { B: "ann:пароль" } });
  assert.equal(Buffer.from(basic.headers.Authorization.slice(6), "base64").toString("utf8"), "ann:пароль");
});

test("examples prefer keywords next to a $ref and handle unions; trees stop on self-referencing maps", () => {
  const s3 = { components: { schemas: {
    Kind: { type: "string", enum: ["component"] },
    M: { type: "object", additionalProperties: { $ref: "#/components/schemas/M" } },
  } } };
  assert.equal(lib.example(s3, { $ref: "#/components/schemas/Kind", examples: ["field"] }), "field");
  assert.equal(lib.example(s3, { anyOf: [{ type: "integer" }, { type: "string" }] }), 0);
  assert.equal(lib.hasChildren(s3, { $ref: "#/components/schemas/M" }), true, "expands lazily, one level per click");
  assert.equal(lib.typeLabel({ type: "string", contentEncoding: "base64" }), "string(base64)");
});

test("array path parameters use simple style", () => {
  const op3 = { parameters: [{ name: "ids", in: "path", required: true, schema: { type: "array", items: { type: "string" } } }] };
  assert.equal(lib.buildRequest({}, op3, "/x/{ids}", "get", "", { params: { 0: "a, b/c" } }).url, "/x/a,b%2Fc");
});

test("document keys like __proto__ stay ordinary keys", () => {
  const s4 = { components: { securitySchemes: { __proto__: { type: "apiKey", in: "header", name: "X-K" } } } };
  Object.defineProperty(s4.components.securitySchemes, "__proto__", { value: { type: "apiKey", in: "header", name: "X-K" }, enumerable: true });
  const op4 = { security: [JSON.parse('{"__proto__": []}')] };
  const noAuth = lib.buildRequest(s4, op4, "/x", "get", "", { params: {}, auth: {} });
  assert.equal(noAuth.headers["X-K"], undefined, "no credential is invented from Object.prototype");
  const ex = lib.example({}, JSON.parse('{"type":"object","properties":{"__proto__":{"type":"string"}}}'));
  assert.equal(Object.keys(ex).join(), "__proto__");
  assert.ok(lib.hasChildren({}, { type: "array", items: { type: "array", items: { type: "object", properties: { a: { type: "string" } } } } }));
});

test("map query parameters explode, csv arrays join, and auth prefers what a page can send", () => {
  const op5 = { parameters: [
    { name: "filter", in: "query", schema: { type: "object", additionalProperties: { type: "string" } } },
    { name: "ids", in: "query", explode: false, schema: { type: "array", items: { type: "string" } } },
  ], security: [{ C: [] }, { B: [] }] };
  const spec5 = { components: { securitySchemes: { C: { type: "apiKey", in: "cookie", name: "s" }, B: { type: "http", scheme: "bearer" } } } };
  const req = lib.buildRequest(spec5, op5, "/s", "get", "", { params: { 0: '{"a":"1","b":"2"}', 1: "x, y" }, auth: { C: "c", B: "t" } });
  assert.equal(req.url, "/s?a=1&b=2&ids=x%2Cy");
  assert.equal(req.headers.Authorization, "Bearer t");
  assert.deepEqual(req.cookies, []);
});

test("curl sends form text with --form-string, so a leading @ is not a file", () => {
  const cmd = lib.curl({ method: "POST", url: "http://h/u", headers: {} }, [["note", "@luna"], ["file", {}]]);
  assert.equal(cmd, `curl -X POST 'http://h/u' --form-string 'note=@luna' -F 'file=@file'`);
});

test("a cookie array is one cookie per element, as the Go client sends it", () => {
  const op6 = { parameters: [{ name: "c", in: "cookie", schema: { type: "array", items: { type: "string" } } }] };
  const req = lib.buildRequest({}, op6, "/c", "get", "", { params: { 0: "a, b" } });
  assert.deepEqual(req.cookies, ["c=a", "c=b"]);
});
