// Diagrams for index.html: the route map, the sequence diagrams and the small figures.
{
const $ = s => document.querySelector(s), $$ = s => [...document.querySelectorAll(s)];
const esc = s => String(s).replace(/[&<>"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]));
const REPO = 'https://github.com/tuvo1106/ozymandias/blob/main/';
for (const a of $$('[data-adr]')) a.href = REPO + 'docs/adr/' + a.dataset.adr + '.md';
for (const a of $$('[data-src]')) a.href = REPO + a.dataset.src;

/* ---------- route map ---------- */
const N = { // name: [x, y, label, width]
  calls:[105,72,'metric calls',116], spans:[270,72,'spans',84], out:[435,72,'log lines',100], other:[610,72,'/metrics, OTel',132],
  statsd:[105,212,'StatsD :8125',118], recv:[270,212,'traces :8126',118], tail:[435,212,'log tailer',104], checks:[610,212,'checks, OTLP',124],
  agg:[105,262,'aggregator',110], samp:[270,262,'count, sample',122], pipe:[435,262,'parse, redact',118],
  fwd:[187,314,'forwarder',104],
  intake:[300,440,'intake',86],
  qser:[90,494,'series',76], qsk:[205,494,'sketches',88], qtr:[320,494,'traces',76], qlog:[435,494,'logs',66],
  tsdb:[90,566,'metric store',110], sk:[205,566,'sketch store',110], tr:[320,566,'trace store',104], log:[435,566,'log store',92],
  api:[190,626,'query engine',116], mon:[400,626,'monitors',92],
  ui:[190,718,'your browser',118], ext:[400,718,'Discord, email, webhook',190],
};
const ROUTES = {
  'A metric': [[['calls','statsd','agg','fwd','intake','qser','tsdb']], [
    'Your app sends a line over <b>UDP</b> and moves on. It may be lost.',
    'The agent adds it to a ten-second bucket.',
    'The forwarder sends one point per series and retries until ozyd answers.',
    'Intake makes it durable in the queue, then answers.',
    'A consumer moves it to the metric store.']],
  'A percentile': [[['calls','statsd','agg','fwd','intake','qsk','sk'],['qsk','tsdb']], [
    'A <code>distribution</code> call travels like any metric.',
    'The agent folds the values into a sketch, which summarises them in a few hundred bytes.',
    'The sketch goes to the sketch store.',
    'Its exact count, sum, min and max go to the metric store as ordinary series.']],
  'A trace': [[['spans','recv','samp','fwd','intake','qtr','tr'],['samp','agg','fwd']], [
    'The SDK posts a finished group of spans.',
    'The agent counts <b>every</b> span first. The counts travel as metrics.',
    'Then it picks which traces to keep as examples.',
    'Kept spans go to the trace store.']],
  'A log line': [[['out','tail','pipe','intake','qlog','log']], [
    'The tailer reads new lines from a file or container.',
    'The pipeline parses them and removes secrets.',
    'It sends one batch and waits for the answer, with no queue of its own.',
    'Only after the answer does the agent save its place in the file.']],
  'No SDK': [[['other','checks','fwd','intake','qser','tsdb']], [
    'The agent polls a <code>/metrics</code> page, Redis, Postgres or Docker.',
    'A stock OpenTelemetry SDK can also push to it.',
    'Readings are already one value per series, so polled metrics skip the aggregator.']],
  'A chart': [[['ui','api','tsdb'],['api','sk']], [
    'The browser posts all of a dashboard\'s queries as one batch.',
    'The engine reads series from the metric store, and sketches when a percentile is asked for.',
    'It reduces over time, then combines groups, and returns lines.']],
  'An alert': [[['tsdb','mon','ext'],['log','mon']], [
    'A monitor runs its query on a fixed beat, over a window that ended 30 seconds ago.',
    'A change of state is saved together with the message it owes.',
    'The message is then delivered, and retried if that fails.']],
};
const curve = (a, b) => { const [x,y] = N[a], [u,v] = N[b], m = (y+v)/2; return y === v ? `M${x} ${y}L${u} ${v}` : `M${x} ${y}C${x} ${m} ${u} ${m} ${u} ${v}`; };
function map(pick) {
  const [paths, words] = ROUTES[pick], on = new Set(paths.flat());
  const land = (x, y, w, h) => `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="4" fill="var(--nav-on)"/>`;
  const all = new Set(Object.values(ROUTES).flatMap(r => r[0]).flatMap(p => p.slice(1).map((b, i) => p[i]+'>'+b)));
  const hot = new Set(paths.flatMap(p => p.slice(1).map((b, i) => p[i]+'>'+b)));
  const title = (x, y, t, a='end') => `<text x="${x}" y="${y}" font-size="19" font-weight="700" text-anchor="${a}">${t}</text>`;
  const sea = (y, t) => `<text x="672" y="${y}" font-size="13.5" text-anchor="end" font-style="italic">${t}</text>`;
  $('#map').innerHTML = `<svg viewBox="0 0 720 750" role="img" aria-label="Map of ozymandias with the route of ${esc(pick.toLowerCase())} highlighted">` +
    land(18,14,684,94) + land(18,166,684,182) + land(18,404,684,256) + land(122,692,136,50) + land(296,692,208,50) +
    title(672,46,'Your apps') + title(672,318,'agent') + title(672,452,'ozyd') +
    `<text x="672" y="499" font-size="13.5" text-anchor="end">durable queue</text><text x="672" y="571" font-size="13.5" text-anchor="end">stores</text>` +
    sea(141,'UDP: fast, may be lost') + sea(382,'HTTP: retried until acknowledged') +
    [...all].filter(e => !hot.has(e)).map(e => `<path d="${curve(...e.split('>'))}" fill="none" stroke="var(--nav-dim)" stroke-opacity=".4" stroke-width="2"/>`).join('') +
    [...hot].map(e => `<path d="${curve(...e.split('>'))}" fill="none" stroke="var(--accent)" stroke-width="6" stroke-linecap="round"/>`).join('') +
    Object.entries(N).map(([k, [x,y,t,w]]) => { const h = on.has(k); return `<rect x="${x-w/2}" y="${y-15}" width="${w}" height="30" rx="4" fill="${h ? 'var(--accent)' : 'var(--nav)'}" stroke="${h ? 'var(--accent)' : 'var(--nav-dim)'}"/><text x="${x}" y="${y+5}" text-anchor="middle" font-size="14.5" font-weight="600" style="fill:${h ? 'var(--on-accent)' : 'var(--ink)'}">${t}</text>`; }).join('') + '</svg>';
  $('#legend').innerHTML = words.map(w => `<li>${w}</li>`).join('');
  for (const b of $$('#picks button')) b.setAttribute('aria-pressed', b.textContent === pick);
}
$('#picks').innerHTML = Object.keys(ROUTES).map(r => `<button type="button">${r}</button>`).join('');
$('#picks').addEventListener('click', e => { if (e.target.matches('button')) map(e.target.textContent); });
map('A metric');

/* ---------- sequence diagrams ----------
   a: actors [name, place]. s: steps, each one of
   {p} a phase heading, {n,f,t} a note across actors, or [from, to, label, detail, flags]
   flags: r reply, k the step that matters, x a failure. */
const SEQ = {
metric: { a:[['App code','your process'],['SDK','your process'],['StatsD server','agent'],['Aggregator','agent'],['Forwarder','agent'],['Intake','ozyd']], s:[
  {p:'In your process'},
  [0,1,'increment("http.request.count")','If <code>OZY_AGENT_HOST</code> is not set, the SDK opens nothing and does nothing.'],
  [1,2,'http.request.count:1|c|#route:/pay','One text line over UDP. There is no reply and no retry. If the socket is full the packet is dropped, which is better than a slow app.','k'],
  {p:'In the agent'},
  [2,2,'queue, then parse','Two readers empty the socket into a queue of 1,024 packets, and two workers parse them. If the queue is full, the packet is dropped and counted.'],
  [2,3,'Add(sample)','Names and tags are normalised, and tags are sorted so that order does not matter.'],
  [3,3,'sum into a 10 s bucket','Type, name and tags together pick the bucket. The map is split into 16 locked parts so workers rarely wait for each other.'],
  [3,4,'one point per series','Once a second the agent looks for finished buckets. So a chart runs about 5 seconds behind on average, and 11 at worst.','k'],
  [4,4,'split, gzip, hold','At most 5,000 series or 2 MiB per payload, and 64 MiB waiting in memory.'],
  {p:'Over the network'},
  [4,5,'POST /v1/series','Retried on network errors, 401, 408, 429 and 5xx. Any other 4xx is the agent\'s own mistake, so a retry would only repeat it.'],
  [5,4,'202, and what was refused','Each series is judged alone. The next diagram shows what happens before this answer.','r'],
]},
queue: { a:[['Forwarder','agent'],['Intake','ozyd'],['Queue topic','ozyd'],['Consumer','ozyd'],['Store','ozyd']], s:[
  {p:'Accept'},
  [0,1,'POST /v1/series',''],
  [1,1,'check, decode, validate','Anything the sender got wrong is reported in the answer, while the sender is still listening.'],
  [1,2,'Produce(batch)','Appended to a log file with a numbered position, its offset.'],
  [2,2,'wait for the shared fsync','A syncer waits about 1 ms for company and then forces everything to disk once. Everyone waiting is released together.','k'],
  [2,1,'offset',''  ,'r'],
  [1,0,'202: durable, not yet stored','From here no crash of ozyd can lose the batch.','r'],
  {p:'Store'},
  [3,2,'Poll, up to 64 records','It may read only what has been synced. Otherwise a store could hold a record that the queue forgets in a crash.'],
  [3,4,'Append each record','If the store fails, the same record is retried, waiting from 100 ms up to 5 s. A record that cannot be decoded is counted and skipped.'],
  [3,4,'Sync once','One fsync covers the whole batch. Syncing per record made this about four times slower.','k'],
  [3,2,'Commit(offset)','A 12-byte file, replaced in one atomic step.'],
  {p:'If ozyd is killed after the sync and before the commit'},
  [2,3,'the same records again','The saved offset still points before the batch, so the work is repeated.','x'],
  [3,4,'Append again: no change','Every store treats the repeat as already done. The table below says how.'],
  [3,2,'Commit(offset)',''],
]},
append: { a:[['Request A','ozyd'],['Request B','ozyd'],['Head (memory)','ozyd'],['Write-ahead log','ozyd'],['Disk','disk']], s:[
  [0,2,'Append(batch A)','Takes the commit lock.'],
  [2,2,'find series, check limits','Too old, or one series too many for this metric: refused alone, with a reason.'],
  [2,3,'Log(series, samples)','Written to the file, though not yet forced to disk. New series are defined before their samples.'],
  [2,2,'apply to chunks, unlock','Readers can now see the samples, a few milliseconds before they are durable. That was a deliberate trade.','k'],
  [0,3,'Sync()','Called after the lock is released.'],
  [3,4,'fsync 1','About 4 ms on the test Mac.'],
  [1,2,'Append(batch B)','Gets in while fsync 1 is running. Before this design it would have waited outside.'],
  [1,3,'Sync(): wait','Batch B may have missed fsync 1, so it waits for the next.'],
  [3,0,'A is durable: answer','Nobody is told "stored" before this moment.','r'],
  [3,4,'fsync 2, for B and all others','However many arrived, they share this one.','k'],
  [3,1,'B is durable: answer','If the fsync fails, everyone in the group is told so, and the log stops for good.','r'],
]},
cut: { a:[['Maintenance loop','ozyd'],['Head (memory)','ozyd'],['Block list','ozyd'],['blocks/','disk'],['wal/','disk']], s:[
  [0,1,'holds 3 hours or more?','That is 1.5 block ranges. The extra half leaves room for late samples.'],
  [0,1,'Freeze(before the cut)','New samples in this range are now refused. Otherwise they could be accepted, missed by the copy and then deleted.','k'],
  [0,1,'read all samples below the cut','With no lower limit, so the block holds exactly what will be dropped.'],
  [0,3,'write, fsync, rename','Everything goes into a <code>.tmp</code> directory. The rename is the commit: a block exists completely or not at all.','k'],
  [0,2,'publish the block','Before memory forgets, so no query falls in between.'],
  [0,1,'Truncate(below the cut)',''],
  [0,4,'checkpoint, drop old segments','Anything the head still holds is copied forward first. Then whole old files are deleted.'],
  [0,3,'merge 3 blocks into 1','Merging writes a new block and then deletes the sources. It waits for any query still reading them.'],
  [0,3,'delete blocks past 15 days','Retention removes whole blocks and never rewrites one.'],
]},
query: { a:[['Browser','browser'],['Query API','ozyd'],['Evaluator','ozyd'],['Metric store','ozyd'],['Sketch store','ozyd']], s:[
  [0,1,'POST /api/v1/query/batch','All the widgets on a dashboard, in one request.'],
  [1,1,'take one of 8 read slots','Up to 32 more requests wait for at most 2 s. Past that the answer is 503, so queries cannot starve ingest.'],
  [1,2,'parse, then plan one grid','A hand-written parser keeps positions, so an error can name the column. The grid aims for about 300 points.'],
  [2,3,'Select(metric, filters, range)','At most 1,000 series per query. Past that, the error suggests a filter or a group.'],
  [3,3,'read the head, then blocks','In that order. A block cut in between can then only show a sample twice, and the merge removes the copy.','k'],
  [3,2,'series and samples','','r'],
  [2,2,'reduce each series over time','A gauge averages and a count sums. The result is kept for other widgets in this batch.'],
  {p:'Only for a percentile, in place of the three steps above'},
  [2,3,'which series have .count?','The metric store owns the tag index for both stores.'],
  [2,4,'read their sketches',''],
  [2,2,'merge, then take the percentile','Merge first. Percentiles themselves cannot be averaged.','k'],
  {p:'For every query'},
  [2,2,'group, convert, fill, arithmetic','In that order. Filling before grouping would invent hosts that reported zero.'],
  [2,1,'lines and warnings','','r'],
  [1,0,'one result per query','A widget with a broken query shows its own error, and the others still draw.','r'],
]},
logship: { a:[['Log file','your process'],['Tailer','agent'],['Pipeline','agent'],['Saved positions','agent'],['Intake, queue','ozyd'],['Log store','ozyd']], s:[
  [0,1,'new bytes','The file is checked every second. Containers are read through the Docker API and resumed by timestamp.'],
  [1,2,'whole events','Lines of one stack trace are joined into one event.'],
  [2,2,'exclude, limit, parse','Health checks are dropped first, before any work is spent on them.'],
  [2,2,'remap, then redact','Redaction sees the final text of every field.','k'],
  [2,4,'POST /v1/logs','One batch at a time. The agent waits for the answer.'],
  [4,2,'202: durable','Given after the queue\'s fsync, as for every signal.','r'],
  [1,3,'save the file offset','Only now. If the agent dies earlier, it reads the same lines again.','k'],
  {p:'Inside ozyd, a moment later'},
  [4,5,'Append(batch)','A consumer writes the store\'s own log and then the in-memory head of each stream.'],
  [5,5,'seal at 256 KiB or 5 min','A compressed block plus its filter, added to one file per stream per day. Old logs are then removed by deleting a day\'s files.'],
]},
logread: { a:[['Browser','browser'],['Logs API','ozyd'],['Log store','ozyd'],['Live-tail hub','ozyd'],['Consumer','ozyd']], s:[
  {p:'Search'},
  [0,1,'service:api "card declined"',''],
  [1,2,'labels, and the rest','The planner splits the query. <code>service</code> is indexed; the words are not.'],
  [2,2,'pick streams by label','The head and the block list are captured under one lock, so each log is seen exactly once.'],
  [2,2,'ask each block\'s filter','"Definitely not here" skips the block without unpacking it.','k'],
  [2,2,'unpack, match, merge','Newest first, and it stops when the page is full. A scan limit prevents runaway searches.'],
  [2,1,'logs and a cursor','The cursor is a time and a sequence number, so paging neither repeats nor skips.','r'],
  [1,0,'one page','','r'],
  {p:'Live tail'},
  [0,1,'GET /logs/tail','A long-lived response that events are written to (server-sent events).'],
  [1,3,'Subscribe(filter)','The same matcher as search, so a query means the same thing in both.'],
  [4,2,'Append(batch)','Stored first.'],
  [4,3,'Publish(batch)','Then shown. A tail never shows a log that the store refused.','k'],
  [3,1,'matching logs','Each viewer has a buffer of 1,000. A slow one loses logs; ingest never waits.'],
  [1,0,'events, and "N dropped"','The viewer is told how many it missed.','r'],
]},
trace: { a:[['Client','browser'],['Web service','your process'],['Redis queue','your process'],['Worker','your process'],['Trace receiver','agent']], s:[
  [0,1,'POST /submissions',''],
  [1,1,'start the root span, decide','Keep or drop is worked out from the trace id, once. Everything later inherits it.','k'],
  [1,1,'child span: postgres.query','Its parent is whatever span is current in this task.'],
  [1,2,'job + {trace id, parent, decision}','Added to the job\'s arguments under <code>_ozymandias</code>.','k'],
  [1,0,'202','','r'],
  [1,4,'this process\'s spans','When the root span ends, the group goes to a background thread. It is sent within about a second, or dropped if that fails.'],
  {p:'Later, in another process'},
  [2,3,'the job','The SDK removes the extra argument, so the function never sees it.'],
  [3,3,'span arq.job, child of enqueue','The time spent queued is recorded as <code>queue.wait_ms</code>.'],
  [3,4,'its own spans, same trace id','ozyd joins the two groups by trace id when the trace is read.'],
  [4,3,'sample rates to use next','','r'],
]},
agenttrace: { a:[['SDK','your process'],['Trace receiver','agent'],['Concentrator','agent'],['Aggregator','agent'],['Sampler','agent'],['Forwarder','agent'],['ozyd','ozyd']], s:[
  [0,1,'POST /v1/traces','Includes traces marked "drop".'],
  [1,1,'validate each span','Eight requests at a time. Others get 429 and the SDK drops that batch. Traces are best-effort.'],
  [1,2,'every span','','k'],
  [2,3,'hits, errors, duration','From entry spans, as ordinary metrics. Resource names are capped, and the rest become <code>_other_</code>.'],
  [1,4,'keep this one?','Kept if the SDK said so, or it has an error (up to 10 a second), or it is the first of its kind in five minutes (up to 5 a second).'],
  [1,5,'kept spans only',''],
  [1,0,'200 and rate_by_service','The SDK uses the new rate for later traces.','r'],
  {p:'Every ten seconds'},
  [3,5,'exact counts and sketches','The service table is built from these.','k'],
  [5,6,'series, sketches, then spans','Sent in that order, so examples wait behind statistics.'],
]},
monitor: { a:[['Scheduler','ozyd'],['Evaluator','ozyd'],['Stores','ozyd'],['meta.db','disk'],['Dispatcher','ozyd'],['Discord','outside']], s:[
  [0,0,'a tick','Each monitor has a fixed offset taken from a hash of its id, so they do not all run at once. One still running skips its turn.'],
  [0,1,'evaluate, as of this tick',''],
  [1,2,'query, ending at now − 30 s','Metrics or logs, through the same engine as the UI.'],
  [1,0,'one value per group','','r'],
  [0,0,'state.Step for each group','A pure function of the old state, the value and the levels.'],
  [0,3,'save state + event + message owed','One SQLite transaction. If it fails, nothing changed, and the next tick decides the same again.','k'],
  [0,4,'rows to deliver','It also rereads the table at startup and every minute, so nothing is stranded.'],
  [4,5,'POST the message','Up to three tries of ten seconds each. Each channel has its own worker, so a broken one delays no other.'],
  [4,3,'delete the row, record the result','Also one transaction. A crash just before it sends the message twice.','k'],
]},
disco: { a:[['Docker','outside'],['Autodiscovery','agent'],['Scheduler','agent'],['Redis check','agent'],['Your container','your process'],['Forwarder','agent']], s:[
  [1,0,'list containers, every 10 s','Read from the Docker socket. That amounts to root access on the host, a documented trade.'],
  [0,1,'labels: ozy.check.redis.*','For example <code>ozy.check.redis.port=6379</code>.','r'],
  [1,1,'fill in %%host%%','The address on the network the agent shares with the container.'],
  [1,2,'add a check','It is removed again when the container goes.'],
  [2,3,'Collect, every 15 s','On its own goroutine, starting at a random moment so that checks spread out. Ten seconds is the limit.'],
  [3,4,'INFO',''],
  [4,3,'running totals','','r'],
  [3,3,'subtract the last reading','The first reading gives nothing, because there is no interval yet.','k'],
  [2,5,'finished series','Straight to the forwarder. There is only one value per interval, so nothing to aggregate.'],
]},
outage: { a:[['Aggregator','agent'],['Forwarder memory','agent'],['Disk buffer','disk'],['ozyd','ozyd']], s:[
  {p:'ozyd is down'},
  [0,1,'a payload every 10 s','The outage does not stop collection.'],
  [1,3,'POST','Connection refused, or a 5xx.','x'],
  [1,1,'wait, 1 s up to 60 s','Random within the limit, so many agents do not return at the same instant.'],
  [1,2,'oldest payloads move to disk','When memory passes 64 MiB, or the agent is stopping. Written and synced.','k'],
  [2,2,'at 512 MiB, drop the oldest','Nobody was promised this data, and after an outage the recent past matters most. The loss is counted.'],
  {p:'ozyd is back'},
  [2,3,'oldest first','Series, then sketches, then spans. Newer data of a kind never overtakes what is on disk.'],
  [3,2,'202','The position is saved every eight payloads, so an agent crash repeats at most eight.','r'],
  [1,3,'then what is in memory','Measured: after 15 minutes down at 20,000 messages a second, all 18 million parsed messages were stored.','k'],
]},
};
const ctx = document.createElement('canvas').getContext('2d');
const wrap = (t, w) => {
  const out = []; let l = '';
  for (const word of t.split(' ')) { const n = l ? l+' '+word : word; if (l && ctx.measureText(n).width > w) { out.push(l); l = word; } else l = n; }
  out.push(l); return out;
};
function drawSeq(box, S, id) {
  const pic = box.querySelector('.pic'), n = S.a.length, W = Math.max(pic.clientWidth, n*126), c = W/n, X = i => c*(i+.5);
  ctx.font = '600 14px ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif';
  let y = 0, num = 0, o = '';
  const text = (x, y, ls, a='middle', extra='') => ls.map((l, i) => `<text x="${x}" y="${y+i*17}" text-anchor="${a}" font-size="14" ${extra}>${esc(l)}</text>`).join('');
  // places above the actors, with the boundaries between them
  const cuts = [];
  for (let i = 0; i < n;) { let j = i; while (j+1 < n && S.a[j+1][1] === S.a[i][1]) j++; o += `<text x="${(X(i)+X(j))/2}" y="15" text-anchor="middle" font-size="14" style="fill:var(--mute)" font-weight="600">${S.a[i][1]}</text><path d="M${X(i)-c/2+8} 22H${X(j)+c/2-8}" stroke="var(--mute)"/>`; if (j < n-1) cuts.push(X(j)+c/2); i = j+1; }
  const heads = S.a.map(a => wrap(a[0], c-22)), hh = Math.max(...heads.map(h => h.length))*17+17;
  heads.forEach((h, i) => { o += `<rect x="${X(i)-c/2+6}" y="30" width="${c-12}" height="${hh}" rx="4" fill="var(--head)"/>` + h.map((l, k) => `<text x="${X(i)}" y="${30+hh/2+5+(k-(h.length-1)/2)*17}" text-anchor="middle" font-size="14" font-weight="600" style="fill:var(--nav-ink)">${esc(l)}</text>`).join(''); });
  y = 30+hh+12; const top = 30+hh; let body = '';
  for (const s of S.s) {
    if (s.p) { ctx.font = '800 14px ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif'; const ls = wrap(s.p, W-30); body += `<rect x="0" y="${y+4}" width="${W}" height="${ls.length*17+9}" fill="var(--raised)"/>` + text(10, y+21, ls, 'start', 'font-weight="700"'); ctx.font = '600 14px ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif'; y += ls.length*17+22; continue; }
    const [f, t, label,, fl=''] = s; num++;
    const col = fl.includes('k') ? 'var(--accent)' : fl.includes('x') ? 'var(--bad)' : 'var(--ink)', mk = `${id}-${fl.includes('k') ? 'k' : fl.includes('x') ? 'x' : 'n'}`;
    const halo = 'style="paint-order:stroke;stroke:var(--bg);stroke-width:5px;stroke-linejoin:round"', dash = fl.includes('r') || fl.includes('x') ? 'stroke-dasharray="6 5"' : '';
    let g, h;
    const dot = (x, yy) => `<circle cx="${x}" cy="${yy}" r="11" fill="${col}"/><text x="${x}" y="${yy+4.5}" text-anchor="middle" font-size="13" font-weight="600" style="fill:${col === 'var(--ink)' ? 'var(--bg)' : col === 'var(--bad)' ? 'var(--on-bad)' : 'var(--on-accent)'}">${num}</text>`;
    if (f === t) {
      const left = f === n-1, sd = left ? -1 : 1, ls = wrap(label, c*(left ? 1 : Math.min(1.5, n-f-.5))-50), b = Math.max(30, ls.length*17+10);
      h = b+14; const yy = y+8;
      g = `<path d="M${X(f)} ${yy+2}h${sd*26}v${b-12}h${-sd*19}" fill="none" stroke="${col}" stroke-width="2" marker-end="url(#${mk})"/>` + text(X(f)+sd*34, yy+b/2+1-(ls.length-1)*8.5, ls, left ? 'end' : 'start', halo) + dot(X(f), yy+2);
    } else {
      const d = Math.sign(t-f), span = Math.abs(t-f)*c, ls = wrap(label, span-34); h = ls.length*17+22; const yy = y+ls.length*17+6;
      g = text((X(f)+X(t))/2+d*6, y+11, ls, 'middle', halo) + `<path d="M${X(f)} ${yy}H${X(t)-d*8}" stroke="${col}" stroke-width="2" ${dash} marker-end="url(#${mk})"/>` + dot(X(f), yy);
    }
    body += `<g class="g" data-i="${num}"><rect x="0" y="${y-3}" width="${W}" height="${h}" fill="transparent"/>${g}</g>`;
    y += h+4;
  }
  const H = y+8, mark = (k, v) => `<marker id="${id}-${k}" viewBox="0 0 10 10" refX="2" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto"><path d="M0 0L10 5L0 10z" fill="${v}"/></marker>`;
  pic.innerHTML = `<svg width="${W}" height="${H}" viewBox="0 0 ${W} ${H}" style="max-width:none" role="img" aria-label="Sequence diagram. The numbered steps are listed beside it."><defs>${mark('n','var(--ink)')}${mark('k','var(--accent)')}${mark('x','var(--bad)')}</defs>` +
    cuts.map(x => `<path d="M${x} ${top+4}V${H}" stroke="var(--mute)" stroke-opacity=".5" stroke-dasharray="2 6" stroke-width="2"/>`).join('') +
    S.a.map((_, i) => `<path d="M${X(i)} ${top}V${H}" stroke="var(--line)" stroke-width="2"/>`).join('') + o + body + '</svg>';
  pick(box, box.dataset.hit);
}
function pick(box, i) {
  box.dataset.hit = i || ''; box.classList.toggle('on', !!i);
  for (const g of box.querySelectorAll('.g')) g.classList.toggle('hit', g.dataset.i === i);
  for (const b of box.querySelectorAll('.list button')) b.setAttribute('aria-pressed', b.dataset.i === i);
}
const ro = new ResizeObserver(es => { for (const e of es) { const b = e.target.parentElement; if (b.dataset.w !== String(e.target.clientWidth)) { b.dataset.w = e.target.clientWidth; drawSeq(b, SEQ[b.dataset.s], b.dataset.s); } } });
// sentence case for the list, but leave code names such as increment() alone
const title = t => /^(increment|http\.|state\.|service:|fsync|ozyd)/.test(t) ? t : t[0].toUpperCase()+t.slice(1);
for (const box of $$('.seq')) {
  box.classList.toggle('wide', SEQ[box.dataset.s].a.length > 5);
  const S = SEQ[box.dataset.s]; let num = 0;
  box.innerHTML = '<div class="pic"></div><div class="list">' + S.s.map(s => s.p ? `<h4>${esc(s.p)}</h4>` : (num++, `<button type="button" aria-pressed="false" data-i="${num}" class="${s[4] || ''}"><b>${num}</b><span><strong>${esc(title(s[2]))}${s[3] && !s[2].endsWith('?') ? '.' : ''}</strong> ${s[3]}</span></button>`)).join('') + '</div>';
  box.addEventListener('click', e => { const t = e.target.closest('[data-i]'); pick(box, t && t.dataset.i !== box.dataset.hit ? t.dataset.i : ''); });
  ro.observe(box.firstChild);
}
document.fonts?.ready.then(() => { for (const b of $$('.seq')) drawSeq(b, SEQ[b.dataset.s], b.dataset.s); });

/* ---------- life of a sample ---------- */
{
  const r = (x, y, w, h, f, t, s='') => `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="4" fill="${f}"/><text x="${x+w/2}" y="${y+h/2+5}" text-anchor="middle" font-size="15" font-weight="600" style="fill:${f === 'var(--head)' ? 'var(--nav-ink)' : f === 'var(--accent)' ? 'var(--on-accent)' : 'var(--ink)'}">${t}</text>${s}`;
  const t = (x, y, s, a='start', e='') => `<text x="${x}" y="${y}" font-size="14.5" text-anchor="${a}" ${e}>${s}</text>`;
  $('#life').innerHTML =
    t(0,38,'In memory','start','font-weight="700"') + t(0,106,'On disk','start','font-weight="700"') +
    r(790,14,200,40,'var(--accent)','head') +
    r(790,82,200,40,'var(--accent)','write-ahead log') +
    [0,1,2].map(i => r(478+i*104,82,98,40,'var(--head)','2 h')).join('') + r(190,82,282,40,'var(--head)','6 h, merged from three') + r(90,82,94,40,'var(--raised)','') +
    `<text x="137" y="107" text-anchor="middle" font-size="15" font-weight="600" style="fill:var(--mute)">expired</text>` +
    `<path d="M90 152H984" stroke="var(--ink)" stroke-width="2"/><path d="M990 152l-10 -5v10z" fill="var(--ink)"/>` +
    t(990,174,'now','end') + t(790,174,'up to 3 hours ago') + t(184,174,'15 days ago','middle') +
    t(790,206,'The same samples twice:') + t(790,225,'fast to read, safe to lose') + t(478,206,'Files that never change,') + t(478,225,'each with its own index') + t(190,206,'Fewer, larger files') + t(190,225,'make long queries cheap');
}

/* ---------- Gorilla encoder ---------- */
{
  const dv = new DataView(new ArrayBuffer(8)), M = (1n<<64n)-1n;
  const bitsOf = v => { dv.setFloat64(0, v); return dv.getBigUint64(0); };
  const varint = n => { let z = BigInt(n) >= 0n ? BigInt(n)*2n : -BigInt(n)*2n-1n, b = 1; while (z > 127n) { z >>= 7n; b++; } return b*8; };
  const lead = x => 64 - x.toString(2).length, trail = x => { let n = 0; while (!(x & 1n)) { x >>= 1n; n++; } return n; };
  const fits = (d, n) => d >= -(2**(n-1)) && d < 2**(n-1);
  const encode = pts => { // bits spent on [time, value] for each sample, as docs/formats/chunk.md
    let pt, pv, pd, L = -1, T = 0;
    return pts.map(([t, v], i) => {
      let tb, vb;
      if (!i) { tb = varint(t); vb = 64; }
      else {
        const d = t-pt, dod = d-pd;
        tb = i === 1 ? varint(d) : dod === 0 ? 1 : fits(dod,14) ? 16 : fits(dod,17) ? 20 : fits(dod,20) ? 24 : 68;
        const x = (bitsOf(v) ^ bitsOf(pv)) & M;
        if (x === 0n) vb = 1;
        else { const l = Math.min(31, lead(x)), r = trail(x); if (L >= 0 && l >= L && r >= T) vb = 2+64-L-T; else { L = l; T = r; vb = 13+64-l-r; } }
        pd = d;
      }
      pt = t; pv = v; return [tb, vb];
    });
  };
  window.__gorilla = encode;
  const T0 = 1790000000000, mk = (f, j = () => 0) => Array.from({length:12}, (_, i) => [T0+i*10000+j(i), f(i)]);
  const jit = [0,3,-2,5,1,-4,2,0,6,-1,3,-3], noise = [.137,.482,.915,.263,.741,.058,.629,.374,.806,.195,.547,.968];
  const SETS = {
    'Steady counter': mk(() => 42), 'Whole-number gauge': mk(i => [12,12,13,13,14,13,12,12,12,15,15,14][i]),
    'Late by milliseconds': mk(() => 42, i => jit[i]), 'Random noise': mk(i => noise[i]),
  };
  const show = k => {
    const pts = SETS[k], b = encode(pts), total = Math.ceil(b.flat().reduce((a, c) => a+c, 0)/8)+2;
    $('#gor').innerHTML = `<div class="bars">${b.map(([t, v], i) => `<div class="r"><span>value ${pts[i][1]}</span><div class="t" title="${t} bits of time, ${v} bits of value"><i style="width:${t/1.28}%;background:var(--series-1)"></i><i style="width:${v/1.28}%;background:var(--series-2)"></i></div><span>${t}+${v} bits</span></div>`).join('')}</div>` +
      `<p><b>${total} bytes</b> in place of ${pts.length*16}. Blue is bits for the time, orange is bits for the value; full width is the raw 128. The first sample is written in full and the rest are differences.</p>`;
    for (const x of $$('#gpick button')) x.setAttribute('aria-pressed', x.textContent === k);
  };
  $('#gpick').innerHTML = Object.keys(SETS).map(k => `<button type="button">${k}</button>`).join('');
  $('#gpick').addEventListener('click', e => { if (e.target.matches('button')) show(e.target.textContent); });
  show('Steady counter');
}

/* ---------- trace waterfall ---------- */
$('#water').innerHTML = [['http.request',0,42,'42 ms','--series-1'],['postgres.query',8,14,'14 ms','--series-2'],['arq.enqueue',28,6,'6 ms','--series-2'],['arq.job',120,180,'180 ms','--series-1'],['container.run',132,140,'140 ms','--series-2'],['postgres.query',278,12,'12 ms','--series-2']]
  .map(([n, s, d, l, c]) => `<div class="r"><span>${n}</span><div class="t"><i style="margin-left:${s/3}%;width:${d/3}%;background:var(${c})"></i></div><span>${l}</span></div>`).join('');

/* ---------- hysteresis ---------- */
{
  const v = [6,8,7,9,11,13,16,19,23,18,22,17,21,24,19,26,22,18,21,16,13,11,9,10,8,7,9,6,8,7], CR = 20, RE = 15;
  const on = []; let a = false, two = 0, one = 0;
  v.forEach((x, i) => { const was = a; a = a ? x > RE : x > CR; if (a && !was) two++; if (x > CR && !(v[i-1] > CR)) one++; on.push(a); });
  const X = i => 90+i*30, Y = q => 250-q*8, t = (x, y, s, e='') => `<text x="${x}" y="${y}" font-size="14.5" ${e}>${s}</text>`;
  const from = on.indexOf(true), to = on.lastIndexOf(true)+1;
  $('#hyst').textContent = `The alert starts above 20 but ends only at 15 or below. The value below crosses 20 upwards ${one} times and sends ${two === 1 ? 'one alert' : two+' alerts'}. With a single threshold it would send ${one}.`;
  $('#mon').innerHTML = `<rect x="${X(from)}" y="0" width="${X(to)-X(from)}" height="250" fill="var(--bad)" fill-opacity=".16"/>` + t((X(from)+X(to))/2, 20, 'ALERT', 'font-weight="700" text-anchor="middle"') + t((X(0)+X(from))/2, 20, 'OK', 'font-weight="700" text-anchor="middle"') + t((X(to)+X(29))/2, 20, 'OK', 'font-weight="700" text-anchor="middle"') +
    `<path d="M90 ${Y(CR)}H960" stroke="var(--bad)" stroke-width="2"/><path d="M90 ${Y(RE)}H960" stroke="var(--ok)" stroke-width="2" stroke-dasharray="7 5"/><path d="M90 250H960" stroke="var(--ink)"/>` +
    t(0, Y(CR)+5, 'critical 20') + t(0, Y(RE)+5, 'recover 15') + t(90, 274, 'one check every 30 seconds') + t(960, 274, 'sample values', 'text-anchor="end"') +
    `<polyline points="${v.map((q, i) => X(i)+','+Y(q)).join(' ')}" fill="none" stroke="var(--series-1)" stroke-width="3" stroke-linejoin="round"/>` + v.map((q, i) => `<circle cx="${X(i)}" cy="${Y(q)}" r="4" fill="var(--series-1)"/>`).join('');
}

/* ---------- decisions ---------- */
const D = [
  ['Shape of the system'],
  ['Two programs with strict internal interfaces','0004-two-binaries-modular-monolith','Dozens of services, as in production','Deployment would eat the time meant for learning mechanisms','It cannot scale past one machine'],
  ['Our own wire protocol and SDKs','0003-own-wire-protocol-and-sdks','OpenTelemetry from the start','Writing the client shows what an SDK really does','More code; OpenTelemetry was added later as a second way in'],
  ['No app-specific code in the core','0008-generic-core','Special cases for the first apps','An app nobody planned for must work too. A lint check enforces it','Every need has to become a general feature or configuration'],
  ['Write the metric and log engines, borrow the rest','0005-storage-engines','Writing every store, or none','They teach the most. Pebble and SQLite are deliberately dull','The hardest bugs in the project'],
  ['Getting data in'],
  ['Put a durable queue before the stores','0061-queued-is-the-default-and-the-chaos-oracle','Store first, then answer','A slow or stopped store no longer turns senders away','Every record is written twice. With a fast disk, direct mode stored more per second'],
  ['Write our own queue','0055-own-queue-not-kafka-or-nats','Kafka or NATS','One producer and four consumers on one machine do not need a broker','No replication'],
  ['Answer when durable, not when stored','0056-queued-intake-answers-on-durability','Wait for the store\'s verdict','Intake stays quick, whatever the stores are doing','A sender does not hear if a store later refuses a point. Counters show it'],
  ['A separate disk buffer in the agent','0058-agent-disk-buffer-own-spool','Reusing the queue','The queue must refuse when full; the agent must drop its oldest','Two similar pieces of code'],
  ['Stop a log after a failed fsync','0055-own-queue-not-kafka-or-nats','Retry it','A retry can report success for data the kernel threw away','One disk error needs a restart'],
  ['Storing'],
  ['Samples are append-only','0011-samples-are-append-only','Last write wins','Editing compressed, immutable data is not practical','No backfill, and late data is refused'],
  ['Readable slightly before durable','0065-direct-mode-appenders-share-the-wal-fsync','Durable first','Writers can share an fsync: 5 to 16 times faster for small writes','A crash can lose a sample that a chart already showed'],
  ['Index five log labels and scan the rest','0039-the-log-store-is-index-light-with-files-as-truth','Index every word','Cheap writes and small storage','A broad search reads a lot'],
  ['Filter on three-letter pieces','0040-per-block-trigram-bloom-filters-in-chunk-format-v2','Filter on whole words','Search finds substrings, and a word filter would miss some','About 11% more disk on top of the compressed logs'],
  ['Set a damaged block aside and start','0064-a-damaged-block-is-quarantined-at-startup','Refuse to start','One bad file should not be a full outage','Queries over that period return less, so the gauge must be watched'],
  ['Asking questions'],
  ['One time grid per request','0016-one-grid-per-query','Resample silently','Arithmetic on mismatched buckets gives believable nonsense','Some queries need an explicit width'],
  ['Merge sketches, and refuse to average percentiles','0015-sketch-storage-and-identity','Store p95 as a number','The average of percentiles is not a percentile','A second store to keep in step'],
  ['A missing tag stays missing','0034-a-missing-group-key-is-an-absence','Label it "N/A"','A made-up value can collide with a real one','One line in a chart may have a shorter name'],
  ['Traces'],
  ['Decide at the start of the trace','0044-head-sampling-in-the-sdk-error-and-rare-in-the-agent','Wait for the whole trace','Nothing has to hold complete traces. The agent rescues errors and rare requests','A rescued trace may be partial'],
  ['Explicit wrapping in Node','0043-explicit-wrapping-instead-of-patching-in-nextjs','Patching modules as they load','Bundlers hide modules from that kind of patch','A few lines in each app'],
  ['Ignore the incoming "sampled" flag','0070-traceparent-and-whose-sampling-decision','Obey it','One misconfigured proxy would make all traces vanish silently','Outsiders can influence sampling unless the edge strips the headers'],
  ['Decode protobuf by hand','0069-hand-written-otlp-receiver','The official library','About 300 lines, and limits can be applied while decoding','Each new field is added by hand. The library checks the result in tests'],
  ['Alerting and access'],
  ['Judge a window that ended 30 seconds ago','0047-monitors-evaluate-behind-now','Read up to now','The newest bucket is incomplete','Every alert is 30 seconds later'],
  ['Recipients come only from the template text','0052-notifiers-come-from-the-template-source','Find @names in the finished message','Otherwise a log line containing @pager could page someone','Routing cannot depend on the data'],
  ['One admin password and hashed API keys','0059-auth-keys-and-one-admin-password','Accounts and roles','Enough for one person or a small server','No record of who changed what'],
];
$('#dec tbody').innerHTML = D.map(d => d.length === 1 ? `<tr><td class="hd" colspan="4">${d[0]}</td></tr>` : `<tr><td><a href="${REPO}docs/adr/${d[1]}.md">${d[0]}</a></td><td>${d[2]}</td><td>${d[3]}</td><td>${d[4]}</td></tr>`).join('');
}
