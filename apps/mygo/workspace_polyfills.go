package main

const workspacePolyfills = `
(function () {
  if (typeof globalThis.structuredClone !== "function") {
    globalThis.structuredClone = function (value) {
      if (value === undefined) return undefined;
      return JSON.parse(JSON.stringify(value));
    };
  }

  if (typeof globalThis.TextEncoder !== "function") {
    function TextEncoder() {}
    TextEncoder.prototype.encode = function (input) {
      var text = String(input);
      var bytes = [];
      for (var index = 0; index < text.length; index += 1) {
        var code = text.charCodeAt(index);
        if (code >= 0xd800 && code <= 0xdbff && index + 1 < text.length) {
          var next = text.charCodeAt(index + 1);
          if (next >= 0xdc00 && next <= 0xdfff) {
            code = 0x10000 + ((code - 0xd800) << 10) + (next - 0xdc00);
            index += 1;
          }
        }
        if (code < 0x80) {
          bytes.push(code);
        } else if (code < 0x800) {
          bytes.push(0xc0 | (code >> 6), 0x80 | (code & 0x3f));
        } else if (code < 0x10000) {
          bytes.push(0xe0 | (code >> 12), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f));
        } else {
          bytes.push(0xf0 | (code >> 18), 0x80 | ((code >> 12) & 0x3f), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f));
        }
      }
      return new Uint8Array(bytes);
    };
    globalThis.TextEncoder = TextEncoder;
  }

  if (!globalThis.crypto) globalThis.crypto = {};
  if (typeof globalThis.crypto.randomUUID !== "function") {
    globalThis.crypto.randomUUID = function () {
      return __mossWorkspaceHost.randomUUID();
    };
  }
  if (typeof globalThis.crypto.getRandomValues !== "function") {
    globalThis.crypto.getRandomValues = function (array) {
      var hex = __mossWorkspaceHost.randomHex(array.length);
      for (var index = 0; index < array.length; index += 1) {
        array[index] = parseInt(hex.slice(index * 2, index * 2 + 2), 16);
      }
      return array;
    };
  }

  if (typeof globalThis.AbortController !== "function") {
    function AbortController() {
      this.signal = { aborted: false };
    }
    AbortController.prototype.abort = function () {
      this.signal.aborted = true;
    };
    globalThis.AbortController = AbortController;
  }

  if (typeof globalThis.URL !== "function") {
    function URL(input) {
      var text = String(input);
      var match = /^([A-Za-z][A-Za-z0-9+.-]*):\/\/([^\/?#]*)([^?#]*)(\?[^#]*)?(#.*)?$/.exec(text);
      if (!match) throw new Error("Invalid URL: " + text);
      this.protocol = match[1].toLowerCase() + ":";
      this.host = match[2];
      this.hostname = match[2].split(":")[0];
      this.pathname = match[3] || "/";
      this.search = match[4] || "";
      this.hash = match[5] || "";
      this.href = this.protocol + "//" + this.host + this.pathname + this.search + this.hash;
    }
    globalThis.URL = URL;
  }

  if (typeof globalThis.URLSearchParams !== "function") {
    function URLSearchParams(input) {
      this.entries = [];
      if (input && typeof input === "object") {
        var keys = Object.keys(input);
        for (var index = 0; index < keys.length; index += 1) {
          this.entries.push([keys[index], String(input[keys[index]])]);
        }
      } else if (input) {
        var parts = String(input).replace(/^\?/, "").split("&");
        for (var partIndex = 0; partIndex < parts.length; partIndex += 1) {
          if (!parts[partIndex]) continue;
          var pair = parts[partIndex].split("=");
          this.entries.push([decodeURIComponent(pair[0] || ""), decodeURIComponent(pair.slice(1).join("=") || "")]);
        }
      }
    }
    URLSearchParams.prototype.append = function (name, value) {
      this.entries.push([String(name), String(value)]);
    };
    URLSearchParams.prototype.toString = function () {
      var parts = [];
      for (var index = 0; index < this.entries.length; index += 1) {
        parts.push(encodeURIComponent(this.entries[index][0]) + "=" + encodeURIComponent(this.entries[index][1]));
      }
      return parts.join("&");
    };
    globalThis.URLSearchParams = URLSearchParams;
  }

  if (typeof globalThis.fetch !== "function") {
    globalThis.fetch = function (input, init) {
      return new Promise(function (resolve, reject) {
        var request = {};
        init = init || {};
        if (init.method) request.method = String(init.method);
        if (init.headers) request.headers = init.headers;
        if (init.body !== undefined && init.body !== null) request.body = String(init.body);
        __mossWorkspaceHost.fetch(String(input), JSON.stringify(request), function (error, responseJson) {
          if (error) {
            reject(new Error(error));
            return;
          }
          var raw = JSON.parse(responseJson);
          resolve({
            ok: Boolean(raw.ok),
            status: Number(raw.status),
            statusText: raw.statusText || "",
            headers: {
              get: function (name) {
                var key = String(name).toLowerCase();
                return raw.headers && raw.headers[key] ? raw.headers[key] : null;
              },
            },
            text: function () {
              return Promise.resolve(raw.body || "");
            },
            json: function () {
              return Promise.resolve(JSON.parse(raw.body || "null"));
            },
          });
        });
      });
    };
  }

  if (!globalThis.console) {
    globalThis.console = {
      log: function (message) { __mossWorkspaceHost.log("info", String(message)); },
      info: function (message) { __mossWorkspaceHost.log("info", String(message)); },
      warn: function (message) { __mossWorkspaceHost.log("warn", String(message)); },
      error: function (message) { __mossWorkspaceHost.log("error", String(message)); },
    };
  }

  if (!globalThis.Intl) globalThis.Intl = {};
  if (typeof globalThis.Intl.DateTimeFormat !== "function") {
    function DateTimeFormat(locale, options) {
      this.locale = locale;
      this.options = options || {};
    }
    DateTimeFormat.prototype.format = function (value) {
      var date = value instanceof Date ? value : new Date(value);
      if (isNaN(date.getTime())) return "";
      var months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
      var utc = String(this.options.timeZone || "").toUpperCase() === "UTC";
      var month = utc ? date.getUTCMonth() : date.getMonth();
      var day = utc ? date.getUTCDate() : date.getDate();
      return months[month] + " " + day;
    };
    globalThis.Intl.DateTimeFormat = DateTimeFormat;
  }
})();
`
