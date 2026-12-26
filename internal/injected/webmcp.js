// Lists or calls the WebMCP tools of this document, in its own world. The facts about the
// browsers come from webMCP.ts of Playwright. Without WebMCP it returns null.
async function (name, input) {
  const context = document.modelContext ?? navigator.modelContext;
  if (!context)
    return null;
  const parsed = text => {
    // Chromium before 155 gives a schema as a string, and a result is one in all.
    if (typeof text !== 'string')
      return text;
    try {
      return JSON.parse(text);
    } catch {
      return text === 'undefined' ? undefined : text;
    }
  };
  // The list has those of frames of the same origin too. Before 160, the owner is "window".
  const tools = (await context.getTools()).filter(t => (t.source ?? t.window ?? window) === window);
  if (!name) {
    const schema = text => typeof parsed(text) === 'object' && parsed(text) || undefined;
    return { tools: tools.map(t => ({
      name: t.name, description: t.description ?? '', inputSchema: schema(t.inputSchema),
      readOnly: !!t.annotations?.readOnlyHint, untrustedContent: !!t.annotations?.untrustedContentHint, consequential: !!t.annotations?.consequentialHint,
    })) };
  }
  const tool = tools.find(t => t.name === name);
  if (!tool)
    return { tools: tools.map(t => ({ name: t.name })), missing: true };
  try {
    return { result: parsed(await context.executeTool(tool, input)) };
  } catch (e) {
    if (!String(e?.message).includes('Failed to parse input'))
      throw e;
    return { result: parsed(await context.executeTool(tool, JSON.stringify(input))) }; // before 155
  }
}
