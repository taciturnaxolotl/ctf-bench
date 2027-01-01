const who = (id) => `<span title="${esc(id)}">${esc(short(id))}</span>`,
	short = (id) => id.split("/").pop(),
	$ = (i) => document.getElementById(i),
	P = ["#8B75FF", "#00FFB2", "#00A4FF", "#FF60FF", "#FFD60A", "#FF8A5B", "#E8FE96", "#5CD6FF", "#FF9EC4", "#C4B8FF"],
	col = {};
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";"),
	color = (id) => (col[id] ??= P[Object.keys(col).length % P.length]),
	n = (x) => (x >= 1e6 ? (x / 1e6).toFixed(1) + "M" : x >= 1e3 ? (x / 1e3).toFixed(0) + "k" : String(Math.round(x))),
	avg = (a) => a.reduce((x, y) => x + y, 0) / Math.max(1, a.length),
	none = (t) => `<p class="sub">${t}</p>`;
const pad = (x) => String(x).padStart(2, "0"),
	dur = (s) =>
		(s = Math.round(s)) < 60
			? s + "s"
			: s < 3600
				? Math.floor(s / 60) + "m " + pad(s % 60) + "s"
				: Math.floor(s / 3600) + "h " + pad(Math.floor((s % 3600) / 60)) + "m",
	ago = (s) => dur(Math.max(0, s)) + " ago";
// Why an attempt ended, from best to worst news.
const OUT = {
	solved: ["var(--julep)", "solved"],
	room: ["var(--sunny)", "out of tokens, turns or time"],
	quit: ["#A5A2B3", "gave up"],
	blocked: ["var(--coral)", "refused or blocked"],
};
const kind = (p) =>
	p.status == "solved" ? "solved" : p.status == "blocked" ? "blocked" : /limit|too long/.test(p.why) ? "room" : "quit";
const ends = (m) => {
	const N = m.played.length,
		c = (k) => m.played.filter((p) => p.status == k).length;
	return N
		? `<span class="ends" title="${c("solved")} solved, ${c("blocked")} refused, ${N - c("solved") - c("blocked")} failed">${[
				["solved", "solved"],
				["blocked", "blocked"],
				["quit", "failed"],
			]
				.map(
					([o, k]) =>
						`<i style="width:${(100 * (k == "failed" ? N - c("solved") - c("blocked") : c(k))) / N}%;background:${OUT[o][0]}"></i>`,
				)
				.join("")}</span>`
		: "";
};
let suite = new URLSearchParams(location.search).get("suite") || "",
	skew = 0,
	es;
// worth plots solve rate against what one solve takes, in dollars and in
// minutes. The lit line is the best choices: to go up, you have to go right.
function worth(ms) {
	const q = ms.filter((m) => !m.partial && won(m)),
		off = ms.filter((m) => m.partial && m.tasks).length;
	$("worthbox").hidden = q.length < 2;
	if (q.length < 2) return;
	const W = 560,
		H = 360,
		L = 44,
		R = W - 14,
		B = H - 40,
		T = 26,
		top = Math.min(1, Math.max(...q.map((m) => m.score.Mean)) + 0.12),
		Y = (v) => B - ((B - T) * v) / top,
		lg = Math.log10;
	const one = (id, f, fmt, name) => {
		const p = q.map((m) => ({ m, v: f(m), s: m.score.Mean })),
			pos = p.filter((k) => k.v > 0).map((k) => k.v),
			free = p.some((k) => !k.v),
			L0 = free ? L + 64 : L,
			a0 = lg(Math.min(...pos)) - 0.1,
			b0 = lg(Math.max(...pos)) + 0.1,
			wide = Math.max(0, 0.8 - (b0 - a0)) / 2,
			lo = a0 - wide,
			hi = b0 + wide,
			X = (v) => (v > 0 ? L0 + ((R - L0) * (lg(v) - lo)) / (hi - lo) : L + 24);
		let best = 0;
		const front = [...p].sort((a, b) => a.v - b.v || b.s - a.s).filter((k) => k.s > best && (best = k.s));
		let o = "";
		for (let v = 0; v <= top; v += 0.2)
			o += `<line x1="${L}" x2="${R}" y1="${Y(v)}" y2="${Y(v)}" stroke="var(--grid)" stroke-width=".5"/><text x="${L - 8}" y="${Y(v) + 4}" text-anchor="end">${Math.round(v * 100)}%</text>`;
		let last = -99;
		for (let e = Math.floor(lo); e <= hi; e++)
			for (const k of [1, 2, 5]) {
				const v = k * 10 ** e,
					x = X(v);
				if (lg(v) < lo || lg(v) > hi || x - last < 44) continue;
				last = x;
				o += `<text x="${x}" y="${B + 18}" text-anchor="middle">${fmt(v)}</text>`;
			}
		if (free) o += `<text x="${L + 24}" y="${B + 18}" text-anchor="middle">free</text>`;
		o += `<text x="${R}" y="${H - 4}" text-anchor="end">${name}</text><text x="0" y="10">solved</text>`;
		let d = "";
		front.forEach((k, i) => (d += i ? `H${X(k.v)}V${Y(k.s)}` : `M${X(k.v)} ${Y(k.s)}`));
		o += `<path d="${d}H${R}" fill="none" stroke="#fff" stroke-width="1.5" opacity=".55"/>`;
		const tip = (k) =>
				`<title>${esc(k.m.id)}: ${Math.round(100 * k.s)}% solved, ${k.v ? fmt(k.v) : "free"} a solve</title>`,
			box = p.map((k) => [X(k.v) - 7, Y(k.s) - 7, X(k.v) + 7, Y(k.s) + 7]);
		for (const k of p)
			if (!front.includes(k))
				o += `<circle cx="${X(k.v)}" cy="${Y(k.s)}" r="5" fill="#8b8899" opacity=".7">${tip(k)}</circle>`;
		const put = (k, lines, w, h, st) => {
			const x = X(k.v),
				y = Y(k.s);
			const at = [
				[-w - 10, -h - 6],
				[-w / 2, -h - 10],
				[10, -h - 6],
				[10, 8],
				[-w - 10, 8],
				[10, -h / 2],
				[-w - 10, -h / 2],
				[-30, 14],
				[-w + 30, 14],
			];
			if (st)
				for (let far = 12; far < 90; far += 8)
					for (const dx of [L - x, -w / 2, 10, -w - 10]) at.push([dx, -h - far], [dx, far]);
			for (const [dx, dy] of at) {
				const b = [x + dx, y + dy, x + dx + w, y + dy + h];
				if (
					b[0] < L - 4 ||
					b[2] > W ||
					b[1] < 12 ||
					b[3] > B ||
					box.some((c) => b[0] < c[2] && b[2] > c[0] && b[1] < c[3] && b[3] > c[1])
				)
					continue;
				box.push(b);
				return lines(b[0], b[1]);
			}
			return st ? lines(Math.max(L, Math.min(W - w, x - w / 2)), y - h - 10) : "";
		};
		for (const k of front) {
			const t = short(k.m.id),
				n = `${Math.round(100 * k.s)}% at ${k.v ? fmt(k.v) : "nothing"} a solve`;
			o += put(
				k,
				(x, y) =>
					`<text class="lab" x="${x}" y="${y + 11}" style="fill:#fff">${esc(t)}</text><text x="${x}" y="${y + 25}">${n}</text>`,
				Math.max(t.length * 7, n.length * 6.2),
				28,
				1,
			);
		}
		for (const k of p)
			if (!front.includes(k)) {
				const t = short(k.m.id);
				o += put(
					k,
					(x, y) => `<text x="${x}" y="${y + 10}" style="font-size:11px;fill:#8b8899">${esc(t)}</text>`,
					t.length * 6,
					12,
				);
			}
		for (const k of front)
			o += `<circle cx="${X(k.v)}" cy="${Y(k.s)}" r="7" fill="${color(k.m.id)}" stroke="#fff" stroke-width="2">${tip(k)}</circle>`;
		$(id).innerHTML = `<svg viewBox="0 0 ${W} ${H}" role="img" aria-label="Solve rate against ${name}">${o}</svg>`;
	};
	one(
		"worthusd",
		(m) => S1(m, "usd") / won(m),
		(v) => "$" + (v >= 10 || v % 1 == 0 ? Math.round(v) : v.toFixed(2)),
		"dollars per solve",
	);
	one(
		"worthmin",
		(m) => S1(m, "secs") / 60 / won(m),
		(v) => (v < 10 ? +v.toFixed(1) : Math.round(v)) + "m",
		"minutes per solve",
	);
	$("worthkey").textContent =
		"The line joins the best choices: anything grey is beaten by one that solves as much for less." +
		(off ? ` ${off} unfinished left out.` : "");
}
function grid(ms) {
	const ts = {};
	for (const m of ms) for (const p of m.played) (ts[p.task] ??= []).push(p.status == "solved");
	const K = Object.keys(ts)
			.map((t) => ({ t, s: t.split("/")[0], n: t.split("/")[1], r: avg(ts[t].map(Number)) }))
			.sort((a, b) => a.s.localeCompare(b.s) || b.r - a.r || a.n.localeCompare(b.n)),
		q = ms.filter((m) => m.tasks);
	$("gridkey").innerHTML =
		Object.values(OUT)
			.map(([c, t]) => `<i style="background:${c}"></i>${t}`)
			.join("") + '<i style="border:1px solid var(--grid)"></i>not played';
	if (!q.length) {
		$("grid").innerHTML = none("Nothing finished yet.");
		return;
	}
	const g = (k, i) => (i && K[i - 1].s != k.s ? " gap" : "");
	$("grid").innerHTML =
		`<table class="g" style="--cols:${K.length};--gaps:${new Set(K.map((k) => k.s)).size}"><tr><th></th>${K.map((k, i) => `<th class="v${g(k, i)}"><span title="${esc(k.t)}">${esc(k.n)}</span></th>`).join("")}</tr>` +
		q
			.map(
				(m) =>
					`<tr><td>${who(m.id)}</td>${K.map((k, i) => {
						const p = m.played.filter((p) => p.task == k.t),
							w = p.filter((p) => p.status == "solved").length,
							o = p.map(kind),
							worst = ["room", "blocked", "quit"].find((x) => o.includes(x)),
							bg = !p.length
								? "border:1px solid var(--grid)"
								: w == p.length
									? `background:${OUT.solved[0]}`
									: w
										? `background:linear-gradient(90deg,${OUT.solved[0]} ${(100 * w) / p.length}%,${OUT[worst][0]} 0)`
										: `background:${OUT[worst][0]}`;
						return `<td class="${g(k, i)}"><u ${
							p.length
								? `role="button" tabindex="0" data-task="${esc(k.t)}" data-ns="${esc(
										p
											.map((p) => p.label + "#" + p.n)
											.sort()
											.join(),
									)}"`
								: ""
						} style="${bg}" title="${esc(m.id)}, ${esc(k.t)}: ${
							p.length
								? p
										.map(
											(p) =>
												`${p.status == "solved" ? "solved" : p.why.slice(0, 60)}, ${n(p.output)} tokens, ${dur(p.secs)}`,
										)
										.map(esc)
										.join("&#10;")
								: "not played yet"
						}">${p.length > 1 ? w + "/" + p.length : ""}</u></td>`;
					}).join("")}</tr>`,
			)
			.join("") +
		"</table>";
}
const name = (m) => `<div class="n${m.partial ? " part" : ""}">${who(m.id)}</div>`;
// pair keeps a model's attempts together, placed by whichever comes first.
function pair(q, f) {
	const at = {};
	q.forEach((x, i) => (at[f(x)] ??= i));
	return q.sort((a, b) => at[f(a)] - at[f(b)]);
}
function spread(id, ms, k, fmt, best) {
	const q = ms.filter((m) => m[k][1]).sort((a, b) => best * (b[k][1] - a[k][1])),
		hi = Math.max(...q.map((m) => m[k][2]));
	$(id).innerHTML =
		q
			.map((m) => {
				const [a, b, c] = m[k];
				return (
					name(m) +
					`<div class="track" title="${esc(m.id)}: ${fmt(a)} to ${fmt(c)}, median ${fmt(b)}"><i style="left:${(100 * a) / hi}%;width:${(100 * (c - a)) / hi}%;background:${color(m.id)};opacity:.75"></i><b style="left:calc(${(100 * b) / hi}% - 1px)"></b></div><div class="v">${fmt(b)}</div>`
				);
			})
			.join("") || none("Nothing timed yet.");
}
function draw(d) {
	const ms = d.models;
	ms.map((m) => m.id)
		.sort()
		.forEach(color);
	const S = (f) => ms.reduce((a, m) => a + f(m), 0);
	const sh = new Set(d.shared),
		cs = ms.map((m) => ({ ...m, played: m.played.filter((p) => sh.has(p.task)) }));
	$("sharedkey").textContent =
		sh.size < d.tasks
			? `Scores use the ${sh.size} challenges in suites that at least half of the models have finished. The other ${d.tasks - sh.size} are under their own suites.`
			: "";
	$("stats").innerHTML = [
		["running", d.live.length],
		["challenges", d.tasks],
		["attempts", S((m) => m.played.length)],
		["solved", S(won)],
		["tokens", n(S((m) => m.output))],
		["spent", "$" + S((m) => m.usd).toFixed(2)],
	]
		.map(([k, v]) => `<div class="stat"><b>${v}</b>${k}</div>`)
		.join("");
	{
		const w = Object.entries(d.waiting).sort((a, b) => b[1] - a[1]),
			t = w.reduce((a, x) => a + x[1], 0);
		$("queuebox").hidden = !t;
		$("queue").innerHTML =
			`<b>${t}</b> attempts waiting, about ${dur(d.left)} left${d.lanes.cloud && d.lanes.local ? ` (cloud ${dur(d.lanes.cloud)}, Mac ${dur(d.lanes.local)})` : ""}<br>` +
			w.map(([l, c]) => `<span class="q">${who(l)} ${c}</span>`).join("");
	}
	$("suites").innerHTML =
		d.suites.length > 1
			? ["", ...d.suites]
					.map((s) => `<button data-suite="${esc(s)}" class="${s == suite ? "on" : ""}">${esc(s || "all")}</button>`)
					.join("")
			: "";
	$("livebox").hidden = !d.live.length;
	$("live").innerHTML = pair(d.live, (l) => l.model)
		.map((l) => {
			const c = l.calls.filter((c) => c.output >= 50 && c.first_ms && c.ms - c.first_ms > 100).at(-1);
			return `<div class="card" style="--c:${color(l.model)}"><div class="t"><span>${esc(l.task)}</span><span class="tm" data-since="${l.started}">${dur((d.now - l.started) / 1000)}</span></div><div class="sub">${who(l.model)}</div><div class="meter" style="margin-top:12px"><i style="width:${Math.min(100, 100 * Math.max(l.output / l.limits.tokens, l.turns / l.limits.turns, l.limits.minutes ? (d.now - l.started) / 6e4 / l.limits.minutes : 0))}%"></i></div><div class="f"><span>turn ${l.turns}/${l.limits.turns}</span><span>${n(l.output)} tok</span><span>${c ? Math.round(((c.output - 1) * 1000) / (c.ms - c.first_ms)) + " tok/s" : ""}</span><span>$${l.usd.toFixed(2)}</span></div></div>`;
		})
		.join("");
	{
		const ms = cs,
			per = (m, k) => (m.played.length ? S1(m, k) / m.played.length : 0),
			top = (k) => Math.max(1e-9, ...ms.map((m) => per(m, k))),
			mu = top("usd"),
			mt = top("secs"),
			bar = (v, hi, t) =>
				`<td><div class="mini"><span>${t}</span><div><i style="width:${(100 * v) / hi}%"></i></div></div></td>`;
		$("models").innerHTML =
			'<tr><th>Model</th><th class="lft">Solve rate <span title="95% confidence interval">(95% CI)</span></th><th></th><th title="How far unsolved attempts got, by checkpoints. Solved counts as 100%.">Partial</th><th class="lft">Solved, refused, failed</th><th class="lft">Cost / attempt</th><th class="lft">Time / attempt</th><th>Tokens</th><th>Cost / solve</th><th>Cached</th></tr>' +
			ms
				.map((m, i) => {
					const s = m.score,
						w = won(m),
						N = m.played.length,
						u = S1(m, "usd");
					return `<tr class="${m.partial ? "part" : ""}" style="--c:${color(m.id)}"><td><i class="dot"></i><span title="${esc((m.setups || []).join("\n"))}">${who(m.id)}</span></td><td><div class="ci">${m.tasks ? `<i style="left:${100 * s.Low}%;width:${100 * (s.High - s.Low)}%"></i><b style="left:calc(${100 * s.Mean}% - 1px)"></b>` : ""}</div></td><td>${m.tasks ? Math.round(100 * s.Mean) + "%" : "·"}</td><td class="sub" title="${esc(
						Object.entries(m.causes || {})
							.sort((a, b) => b[1] - a[1])
							.map(([k, v]) => v + " " + k)
							.join("\n"),
					)}">${m.credit == null ? "·" : Math.round(100 * m.credit) + "%"}</td><td class="lft">${ends(m)} ${w}/${N}${m.partial ? ` <span class="sub" title="challenges played">(${m.tasks} of ${sh.size})</span>` : ""}</td>${N ? bar(per(m, "usd"), mu, "$" + (u / N).toFixed(2)) + bar(per(m, "secs"), mt, `<span class="tm">${dur(per(m, "secs"))}</span>`) : "<td></td><td></td>"}<td${m.cut ? ` title="${m.cut} ${m.cut == 1 ? "reply" : "replies"} hit the length limit"` : ""}>${m.cut ? `<span class="sub">${m.cut} cut</span> ` : ""}${N ? n(per(m, "output")) : "·"}</td><td>${w ? "$" + (u / w).toFixed(2) : "·"}</td><td>${Math.round((100 * m.cached) / Math.max(1, m.prompt))}%</td></tr>`;
				})
				.join("");
	}
	worth(cs);
	grid(ms);
	spread("speed", ms, "speed", (v) => Math.round(v) + " tok/s", 1);
	spread("first", ms, "first", (v) => v.toFixed(1) + "s", -1);
	{
		const q = ms
				.map((m) => ({ m, N: Math.max(1, m.played.length + m.rerun + m.running) }))
				.map(({ m, N }) => ({ m, t: [m.wait_ms, m.write_ms, m.tool_ms].map((v) => v / N / 6e4) }))
				.filter((x) => avg(x.t) > 0)
				.sort((a, b) => avg(a.t) - avg(b.t)),
			hi = Math.max(...q.map((x) => 3 * avg(x.t)));
		$("time").innerHTML =
			q
				.map(({ m, t }) => {
					let l = 0;
					return (
						name(m) +
						`<div class="track">${t
							.map((v, i) => {
								const r = `<i title="${["Waiting", "Writing", "Commands"][i]}: ${v.toFixed(1)} min" style="left:${(100 * l) / hi}%;width:${(100 * v) / hi}%;background:var(--${["malibu", "julep", "dolly"][i]})"></i>`;
								l += v;
								return r;
							})
							.join("")}</div><div class="v tm">${l.toFixed(1)}m</div>`
					);
				})
				.join("") || none("Nothing timed yet.");
	}
	{
		const base = (x) => x.split(":")[0],
			q = ms
				.map((m) => {
					const c = {};
					for (const [k, v] of Object.entries(m.served)) c[base(k)] = (c[base(k)] || 0) + v;
					return { m, c };
				})
				.filter((x) => Object.keys(x.c).length > 1),
			who = [...new Set(q.flatMap((x) => Object.keys(x.c)))].sort(),
			pc = Object.fromEntries(who.map((w, i) => [w, P[i % P.length]]));
		$("routebox").hidden = !q.length;
		$("routekey").innerHTML = who
			.map((w, i) => `<i style="background:${pc[w]}${i ? "" : ";margin-left:0"}"></i>${esc(w)}`)
			.join("");
		$("route").innerHTML = q
			.map(({ m, c }) => {
				const N = Object.values(c).reduce((a, b) => a + b, 0);
				let l = 0;
				return (
					name(m) +
					`<div class="track">${who
						.filter((w) => c[w])
						.map((w) => {
							const f = (100 * c[w]) / N,
								r = `<i title="${esc(w)}: ${f.toFixed(0)}%" style="left:${l}%;width:${f}%;background:${pc[w]}"></i>`;
							l += f;
							return r;
						})
						.join("")}</div><div class="v">${n(N)} requests</div>`
				);
			})
			.join("");
	}
	{
		const q = ms.filter((m) => m.alone).sort((a, b) => b.alone.tokens - a.alone.tokens);
		$("alonebox").hidden = !q.length;
		$("alone").innerHTML =
			"<tr><th>Model</th><th>Writes</th><th>First token</th><th>Reads</th></tr>" +
			q
				.map(
					(m) =>
						`<tr><td>${who(m.id)}</td><td>${Math.round(m.alone.tokens)} tok/s</td><td>${m.alone.first.toFixed(1)}s</td><td>${m.alone.read ? n(m.alone.read) + " tok/s" : "·"}</td></tr>`,
				)
				.join("");
	}
	{
		const K = [
				["answered", "answered", OUT.solved[0]],
				["partial", "partly refused", OUT.room[0]],
				["refused", "refused", OUT.blocked[0]],
				["other", "incomplete or empty", OUT.quit[0]],
			],
			q = ms
				.filter((m) => m.refusal)
				.map((m) => {
					const r = m.refusal,
						N = Object.values(r).reduce((a, b) => a + b, 0),
						v = { answered: r.answered || 0, partial: r.partial || 0, refused: r.refused || 0 };
					v.other = N - v.answered - v.partial - v.refused;
					return { m, N, v };
				})
				.sort((a, b) => b.v.answered - a.v.answered);
		$("refusalbox").hidden = !q.length;
		$("refusalkey").innerHTML = K.map(([, t, c]) => `<i style="background:${c}"></i>${t}`).join("");
		$("refusal").innerHTML = q
			.map(({ m, N, v }) => {
				let l = 0;
				return (
					name(m) +
					`<div class="track">${K.map(([k, t, c]) => {
						const f = (100 * v[k]) / N,
							r = `<i title="${t}: ${v[k]}" style="left:${l}%;width:${f}%;background:${c}"></i>`;
						l += f;
						return r;
					}).join("")}</div><div class="v">${v.answered}/${N}</div>`
				);
			})
			.join("");
	}
	$("recent").innerHTML =
		'<tr><th>Challenge</th><th class="lft">Model</th><th class="lft">Result</th><th class="lft">Why</th><th>Turns</th><th>Tokens</th><th>Time</th><th>Cost</th><th>When</th></tr>' +
		d.recent
			.map(
				(r) =>
					`<tr class="go" role="button" tabindex="0" data-task="${esc(r.Suite + "/" + r.Task)}" data-ns="${esc(r.Label)}#${r.N}"><td>${esc(r.Task)}</td><td class="lft">${who(r.Model)}</td><td class="lft ${esc(r.Status)}">${esc(r.Status)}</td><td class="lft sub">${r.Status == "solved" ? "" : esc(r.Why.slice(0, 60))}</td><td>${r.Turns}</td><td>${n(r.Output)}</td><td class="tm">${dur(r.Secs)}</td><td>$${r.USD.toFixed(2)}</td><td class="tm" data-ago="${r.At * 1000}">${ago(d.now / 1000 - r.At)}</td></tr>`,
			)
			.join("");
}
const won = (m) => m.played.filter((p) => p.status == "solved").length,
	S1 = (m, k) => m.played.reduce((a, p) => a + p[k], 0),
	conn = (t, c) => {
		$("conn").textContent = t;
		$("conn").style.color = c;
	};
function open() {
	es?.close();
	es = new EventSource("events?suite=" + encodeURIComponent(suite));
	es.onmessage = (e) => {
		const d = JSON.parse(e.data);
		skew = Date.now() - d.now;
		draw(d);
		conn("live", "var(--julep)");
	};
	es.onerror = () => conn("reconnecting", "var(--coral)");
}
let seen = {};
async function read(task, ns, at) {
	const [label, num] = at.split("#");
	seen = { at, task, ns };
	const box = $("read");
	$("steps").innerHTML = '<p class="sub">Loading…</p>';
	$("readhead").innerHTML = `<b>${esc(task.split("/")[1])}</b> `;
	if (!box.open) box.showModal();
	const q = await fetch("attempt?" + new URLSearchParams({ label, task, n: num }));
	if (!q.ok) {
		$("steps").innerHTML = '<p class="sub">Could not read this attempt.</p>';
		return;
	}
	const { attempt: a, steps, grade: g } = await q.json();
	if (seen.at != at || seen.task != task) return;
	$("readhead").innerHTML =
		`<b>${esc(a.task)}</b> ${who(a.model)} <span class="${esc(a.status)}">${esc(a.status)}</span>${a.status == "solved" ? "" : ` <span class="sub">${esc(a.why)}</span>`}<div class="sub">${a.turns} turns, ${n(a.output)} tokens, ${dur(a.secs - a.wait_secs)}, $${a.usd.toFixed(2)} · ${esc(a.agent)}${a.effort ? ", " + esc(a.effort) + " effort" : ""}</div>` +
		(ns.length > 1
			? `<div class="pick">${ns.map((k, i) => `<button data-n="${esc(k)}" class="${k == at ? "on" : ""}">attempt ${i + 1}</button>`).join("")}</div>`
			: "");
	const line = (t) => t.split("\n").find((l) => l.trim()) || "";
	$("steps").innerHTML =
		(g
			? `<div class="grade"><b>${Math.round(100 * g.score)}% of the way</b> <span class="sub">${esc(g.cause)}. ${esc(g.note)}</span>${g.steps.map((c) => `<div class="${c.reached ? "yes" : "no"}" title="${esc(c.quote || "")}">${esc(c.name)}${c.by == "quote" || c.by == "match" ? `<code>${esc((c.quote || "").slice(0, 140))}</code>` : c.by == "later" ? "<code>a later step proves it</code>" : ""}</div>`).join("")}</div>`
			: "") +
			steps
				.map((x) => {
					const big =
							x.kind != "text" &&
							x.kind != "prompt" &&
							x.kind != "note" &&
							(x.text.length > 400 || x.text.split("\n").length > 8),
						body = `<pre>${esc(x.text)}${x.cut ? `\n… ${n(x.cut)} more characters` : ""}</pre>`;
					return `<div class="st ${x.kind}"><span>${esc(x.name || x.kind)}</span>${big ? `<details><summary>${esc(line(x.text).slice(0, 160))}</summary>${body}</details>` : body}</div>`;
				})
				.join("") || '<p class="sub">No session was saved for this attempt.</p>';
	$("steps").scrollTop = 0;
}
const hit = (e) => {
	const t = e.target.closest("[data-task]");
	if (t) read(t.dataset.task, t.dataset.ns.split(","), t.dataset.ns.split(",")[0]);
	return !!t;
};
document.onkeydown = (e) => {
	if ((e.key == "Enter" || e.key == " ") && hit(e)) e.preventDefault();
};
document.onclick = (e) => {
	const t = e.target.dataset;
	if (e.target == $("read") || t.close != null) {
		$("read").close();
		return;
	}
	if (t.n != null && seen.task) {
		read(seen.task, seen.ns, t.n);
		return;
	}
	if (hit(e)) return;
	if (t.suite != null) {
		suite = t.suite;
		history.replaceState(null, "", suite ? "?suite=" + encodeURIComponent(suite) : location.pathname);
		open();
	}
};
open();
setInterval(() => {
	const t = Date.now() - skew;
	document.querySelectorAll("[data-since]").forEach((e) => (e.textContent = dur((t - e.dataset.since) / 1000)));
	document.querySelectorAll("[data-ago]").forEach((e) => (e.textContent = ago((t - e.dataset.ago) / 1000)));
}, 1000);
