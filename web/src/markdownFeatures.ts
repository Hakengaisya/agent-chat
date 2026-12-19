export function markdownFeatures(text: string): { equations: boolean; code: boolean } {
  const dollar = text.indexOf("$");
  let equations = dollar >= 0 && text.indexOf("$", dollar + 1) >= 0;
  let code = false;
  for (const match of text.matchAll(/(?:`{3,}|~{3,})[ \t]*([^\s`~]*)/g)) {
    const language = match[1]?.toLowerCase();
    if (language === "math") equations = true;
    else if (language && language !== "mermaid") code = true;
    if (code && equations) break;
  }
  return { equations, code };
}
