/**
 * About Maia markdown content. Inlined to avoid raw-loader dependency
 * (Turbopack cannot resolve raw-loader for .md imports).
 */
export const aboutMarkdown = `# ⚡ [About Maia](https://github.com/alaninnovates/maia)

> **Your agent, not your chatbot.**

Maia is an open-source **agent system** built in Go. It runs a composable ReAct loop with 24 middleware, parallel tool execution, persistent memory, and sub-agent delegation — all in a single 17 MB static binary.

---

## 🚀 Core Features

* **ReAct Loop + 24 Middleware**: Safety, memory, loop detection, guardrails, token budgets — all composable.
* **Parallel Tool Execution**: Multiple tool calls run concurrently — delegate 3 research tasks, get results in parallel.
* **Skills + MCP Tools**: Plug, play, or swap tools. Add skills with a markdown file. Connect MCP servers.
* **Sub-Agents**: Decompose complex work into sub-tasks executed by isolated sub-agents.
* **Multi-Channel**: Web, Slack, Feishu, Telegram, Discord, DingTalk, WeChat, WeCom — same agent, multiple surfaces.
* **Single Binary**: Pure Go with no CGO. Static binary. SQLite built-in. One command to start.

---

## 🌟 GitHub Repository

![Star History Chart](https://api.star-history.com/svg?repos=alaninnovates/maia&type=Date)

Explore Maia on GitHub: [github.com/alaninnovates/maia](https://github.com/alaninnovates/maia)

## 🌐 Official Website

Visit the official website of Maia: [maia.dev](https://maia.dev/)

## 📧 Support

If you have any questions or need help, please contact us at [support@maia.dev](mailto:support@maia.dev).

---

## 📜 License

Maia is proudly open source and distributed under the **MIT License**.

---

## 🙌 Acknowledgments

We extend our heartfelt gratitude to the open source projects and contributors who have made Maia a reality. We truly stand on the shoulders of giants.

### Core Frameworks
- **[Go](https://go.dev/)**: A fast, statically-typed language powering our backend agent runtime.
- **[Next.js](https://nextjs.org/)**: A cutting-edge framework for building web applications.

### UI Libraries
- **[Shadcn](https://ui.shadcn.com/)**: Minimalistic components that power our UI.

These outstanding projects form the backbone of Maia and exemplify the transformative power of open source collaboration.

### Special Thanks
Finally, we want to express our heartfelt gratitude to the core authors of Maia:

Without their vision, passion and dedication, \`Maia\` would not be what it is today.
`;
