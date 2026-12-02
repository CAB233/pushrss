export interface OpmlFeedInput {
  url: string;
  title: string;
  category: string;
  siteUrl?: string;
}

export interface OpmlEntry {
  url: string;
  title: string;
  category: string;
}

function escapeXml(value: string): string {
  let clean = "";
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0x20 || code === 0x09 || code === 0x0a || code === 0x0d) {
      clean += value[i];
    }
  }
  return clean
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

function decodeXmlEntities(text: string): string {
  return text.replace(
    /&(amp|lt|gt|quot|apos|#x[0-9a-fA-F]+|#\d+);/g,
    (match, entity: string) => {
      switch (entity) {
        case "amp":
          return "&";
        case "lt":
          return "<";
        case "gt":
          return ">";
        case "quot":
          return '"';
        case "apos":
          return "'";
        default: {
          const cp = entity.startsWith("#x")
            ? Number.parseInt(entity.slice(2), 16)
            : Number.parseInt(entity.slice(1), 10);
          return Number.isFinite(cp) && cp >= 0 && cp <= 0x10FFFF
            ? String.fromCodePoint(cp)
            : match;
        }
      }
    },
  );
}

function parseAttributes(raw: string): Record<string, string> {
  const attrs: Record<string, string> = {};
  const attrRegex = /([A-Za-z_][\w:.-]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g;
  let match: RegExpExecArray | null;
  while ((match = attrRegex.exec(raw)) !== null) {
    attrs[match[1].toLowerCase()] = decodeXmlEntities(
      match[2] ?? match[3] ?? "",
    ).trim();
  }
  return attrs;
}

/** 按分类生成标准 OPML 2.0 XML。 */
export function exportOpml(
  feeds: readonly OpmlFeedInput[],
  createdAt: Date = new Date(),
): string {
  const grouped = new Map<string, OpmlFeedInput[]>();
  for (const feed of feeds) {
    const category = feed.category.trim() || "未分类";
    const bucket = grouped.get(category);
    if (bucket) bucket.push(feed);
    else grouped.set(category, [feed]);
  }
  const lines = [
    '<?xml version="1.0" encoding="UTF-8"?>',
    '<opml version="2.0">',
    "  <head>",
    "    <title>PushRSS 订阅源</title>",
    `    <dateCreated>${escapeXml(createdAt.toUTCString())}</dateCreated>`,
    "  </head>",
    "  <body>",
  ];
  for (const [category, items] of grouped) {
    const escapedCategory = escapeXml(category);
    lines.push(
      `    <outline text="${escapedCategory}" title="${escapedCategory}">`,
    );
    for (const feed of items) {
      const label = escapeXml(feed.title.trim() || feed.url);
      const xmlUrl = escapeXml(feed.url);
      const htmlUrl = feed.siteUrl?.trim()
        ? ` htmlUrl="${escapeXml(feed.siteUrl.trim())}"`
        : "";
      lines.push(
        `      <outline type="rss" text="${label}" title="${label}" xmlUrl="${xmlUrl}"${htmlUrl} />`,
      );
    }
    lines.push("    </outline>");
  }
  lines.push("  </body>", "</opml>", "");
  return lines.join("\n");
}

/** 解析 OPML 文档中的订阅源及父级分类。 */
export function parseOpml(xml: string): OpmlEntry[] {
  const cleaned = xml.replace(/<!--[\s\S]*?-->/g, "");
  if (!/<opml[\s>]/i.test(cleaned)) {
    throw new Error("OPML 格式无效");
  }
  const entries: OpmlEntry[] = [];
  const stack: (string | null)[] = [];
  const tagRegex =
    /<\/outline\s*>|<outline(?:\s+(?:[^"'<>]|"[^"]*"|'[^']*')*)?\s*\/?>/gi;
  let match: RegExpExecArray | null;
  while ((match = tagRegex.exec(cleaned)) !== null) {
    const tag = match[0];
    if (tag.startsWith("</")) {
      stack.pop();
      continue;
    }
    const selfClosing = tag.endsWith("/>");
    const attrText = tag.slice("<outline".length, selfClosing ? -2 : -1);
    const attrs = parseAttributes(attrText);
    const xmlUrl = attrs.xmlurl;
    if (xmlUrl) {
      let category = "未分类";
      for (let i = stack.length - 1; i >= 0; i--) {
        if (stack[i]) {
          category = stack[i]!;
          break;
        }
      }
      entries.push({
        url: xmlUrl,
        title: attrs.title || attrs.text || "",
        category,
      });
      if (!selfClosing) stack.push(null);
    } else if (!selfClosing) {
      stack.push(attrs.text || attrs.title || null);
    }
  }
  return entries;
}
