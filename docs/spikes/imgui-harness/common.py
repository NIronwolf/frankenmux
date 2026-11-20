import re
S=os.environ['S']
def applog(): return open(f'{outdir}/app.log', errors='replace').read()
def wait_pointer(inp, conns=('Meta-0','Meta-1','Meta-2'), x=300, y=300, timeout=60):
    """Poke the pointer on each monitor until the app sees it; returns (monitor, offset)."""
    t0=time.time()
    while time.time()-t0 < timeout:
        for conn in conns:
            inp.move(conn, x, y); time.sleep(0.6); inp.move(conn, x+5, y+5); time.sleep(0.6)
            m = re.findall(r'imgui: status mouse=\{([-\d.e+]+) ([-\d.e+]+)\}', applog())
            if m and float(m[-1][0]) > -1e6:
                print('pointer live on %s after %.1fs' % (conn, time.time()-t0), m[-1]); return conn, (x+5-float(m[-1][0]), y+5-float(m[-1][1]))
    raise SystemExit('pointer never reached the app')
def mark(msg): open(f'{outdir}/app.log','a').write(f'\n### {msg}\n'); print('###',msg, flush=True)
def trig():
    open(f'{outdir}/shots/trigger','w').close(); time.sleep(1.2)
def lastlines(pattern, n=6):
    # Plain-text filter in Python: no shell, so paths and patterns are never interpreted.
    return '\n'.join([l[:230] for l in applog().splitlines() if pattern in l][-n:])
def state(names=('Settings','Queue','Components','Spike')):
    log=applog(); out={}
    for n in names:
        m=re.findall(r'imgui: panel=%s viewport=(\w+) pos=\{([-\d.e+]+) ([-\d.e+]+)\} size=\{([-\d.e+]+) ([-\d.e+]+)\} main=(\w+) docked=(\w+) dockid=(\w+) viewports=(\d+) wpos=\{([-\d.e+]+) ([-\d.e+]+)\} wsize=\{([-\d.e+]+) ([-\d.e+]+)\} mainpos=\{([-\d.e+]+) ([-\d.e+]+)\}'%n, log)
        if m: out[n]=m[-1]
    return out
def show_state(label):
    time.sleep(1.4)
    st=state(); print('STATE',label)
    for n,v in st.items(): print('   %-10s inmain=%-5s docked=%-5s dockid=%-8s win@(%s,%s) %sx%s viewport@(%s,%s) %sx%s viewports=%s mainpos=(%s,%s)'%(n,v[5],v[6],v[7],v[9],v[10],v[11],v[12],v[1],v[2],v[3],v[4],v[8],v[13],v[14]))

# ---- X11 helpers (xdotool against the nested Xwayland) ----
def xenv(): return dict(os.environ, DISPLAY=xdisplay(), XAUTHORITY=xauth() or '')
def xd(*a, t=15):
    r=subprocess.run(['xdotool']+[str(x) for x in a],env=xenv(),capture_output=True,text=True,timeout=t); return (r.stdout+r.stderr).strip()
def xmove(x,y): xd('mousemove',int(x),int(y))
def xdrag(x0,y0,x1,y1,steps=25):
    xmove(x0,y0); time.sleep(.25); xd('mousedown',1); time.sleep(.3)
    for i in range(1,steps+1): xmove(x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps); time.sleep(.04)
    time.sleep(.4); xd('mouseup',1); time.sleep(.6)
def xwindows():
    out=[]
    for w in xd('search','--name','.').split():
        n=xd('getwindowname',w); g=xd('getwindowgeometry',w).replace('\n',' ')
        if 'mutter' in n or 'Failed' in n: continue
        out.append((w,n[:40],g))
    return out
def main_origin():
    st=state(); v=st.get('Settings') or next(iter(st.values())); return float(v[13]),float(v[14])
def check(label, cond, detail=''): print('CHECK %-62s %s %s' % (label, 'PASS' if cond else 'FAIL', detail), flush=True)
def lastval(pat, default=None):
    m=re.findall(pat, applog()); return m[-1] if m else default
def wpos(name):
    st=state((name,)); v=st.get(name); return (float(v[9]),float(v[10]),float(v[11]),float(v[12])) if v else None
def waitfor(pat, timeout=40):
    t0=time.time()
    while time.time()-t0<timeout:
        if re.search(pat, applog()): return True
        time.sleep(.5)
    print('TIMEOUT waiting for', pat); return False
