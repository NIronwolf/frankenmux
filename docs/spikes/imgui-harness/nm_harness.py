#!/usr/bin/env python3
# Runs inside `dbus-run-session`: private bus, nested mutter, input injection via
# org.gnome.Mutter.RemoteDesktop. Usage: nm_harness.py scenario.py
import os, sys, time, subprocess, dbus, glob, json
from dbus.mainloop.glib import DBusGMainLoop
DBusGMainLoop(set_as_default=True)

cfg = os.environ['NM_CFG']
os.environ['XDG_CONFIG_HOME'] = cfg
outdir = os.environ.get('NM_OUT', cfg)
mons = os.environ.get('NM_MONS', '1280x720').split(',')
args = ['mutter', '--wayland', '--devkit', '--wayland-display=nm-0']
for m in mons: args += ['--virtual-monitor', m]
mut = subprocess.Popen(args, stdout=open(f'{outdir}/mutter.log','w'), stderr=subprocess.STDOUT)
bus = dbus.SessionBus()
for _ in range(100):
    if 'org.gnome.Mutter.RemoteDesktop' in bus.list_names(): break
    time.sleep(0.1)
time.sleep(2)
disp = sorted(os.listdir('/tmp/.X11-unix')) if os.path.isdir('/tmp/.X11-unix') else []
def dc():
    o = bus.get_object('org.gnome.Mutter.DisplayConfig','/org/gnome/Mutter/DisplayConfig')
    return dbus.Interface(o,'org.gnome.Mutter.DisplayConfig')
def monitors():
    serial, mons_, lms, props = dc().GetCurrentState()
    out=[]
    for m in mons_:
        conn=str(m[0][0]); modes=[(str(x[0]),float(x[4]),bool(x[6].get('is-current',False))) for x in m[1]]
        out.append((conn,modes))
    return serial, mons_, lms, out
class Input:
    def __init__(self):
        rd = bus.get_object('org.gnome.Mutter.RemoteDesktop','/org/gnome/Mutter/RemoteDesktop')
        self.rdp = dbus.Interface(rd,'org.gnome.Mutter.RemoteDesktop').CreateSession()
        self.rds = bus.get_object('org.gnome.Mutter.RemoteDesktop', self.rdp)
        sid = self.rds.Get('org.gnome.Mutter.RemoteDesktop.Session','SessionId',dbus_interface='org.freedesktop.DBus.Properties')
        sc = bus.get_object('org.gnome.Mutter.ScreenCast','/org/gnome/Mutter/ScreenCast')
        scs = dbus.Interface(sc,'org.gnome.Mutter.ScreenCast').CreateSession({'remote-desktop-session-id': sid})
        self.scs = dbus.Interface(bus.get_object('org.gnome.Mutter.ScreenCast', scs),'org.gnome.Mutter.ScreenCast.Session')
        self.streams = {}
        self.rdi = dbus.Interface(self.rds,'org.gnome.Mutter.RemoteDesktop.Session')
    def record(self, connector):
        sp = self.scs.RecordMonitor(connector, {})
        self.streams[connector] = str(sp)
        self.nodes = getattr(self,'nodes',{})
        o = bus.get_object('org.gnome.Mutter.ScreenCast', sp)
        def added(node, c=connector): self.nodes[c] = int(node)
        o.connect_to_signal('PipeWireStreamAdded', added, dbus_interface='org.gnome.Mutter.ScreenCast.Stream')
        return str(sp)
    def pump(self, secs=0.5):
        from gi.repository import GLib
        end=time.time()+secs
        ctx=GLib.MainContext.default()
        while time.time()<end:
            while ctx.pending(): ctx.iteration(False)
            time.sleep(0.02)
    def shot(self, connector, path):
        self.pump(0.3)
        node = self.nodes.get(connector)
        if node is None: print('no pipewire node for', connector); return False
        r = subprocess.run(['gst-launch-1.0','-q','pipewiresrc',f'path={node}','num-buffers=4','!','videoconvert','!','pngenc','snapshot=true','!','filesink',f'location={path}'],capture_output=True,text=True,timeout=20)
        if r.returncode: print('shot failed', r.stderr[-300:])
        return r.returncode==0
    def start(self):
        self.rdi.Start(); self.pump(1.0)
    def move(self, connector, x, y):
        self.rdi.NotifyPointerMotionAbsolute(self.streams[connector], float(x), float(y))
    def rel(self, dx, dy): self.rdi.NotifyPointerMotionRelative(float(dx), float(dy))
    def button(self, code, down): self.rdi.NotifyPointerButton(int(code), bool(down))
    def key(self, code, down): self.rdi.NotifyKeyboardKeycode(int(code), bool(down))
    def sym(self, sym, down): self.rdi.NotifyKeyboardKeysym(int(sym), bool(down))
    def tap(self, code): self.key(code, True); time.sleep(0.03); self.key(code, False); time.sleep(0.03)
    def tapsym(self, sym): self.sym(sym, True); time.sleep(0.03); self.sym(sym, False); time.sleep(0.03)
    def stop(self):
        try: self.rdi.Stop()
        except Exception: pass
BTN_LEFT=0x110
def drag(inp, conn, x0,y0,x1,y1, steps=25):
    inp.move(conn,x0,y0); time.sleep(.2); inp.button(BTN_LEFT,True); time.sleep(.25)
    for i in range(1,steps+1):
        inp.move(conn, x0+(x1-x0)*i/steps, y0+(y1-y0)*i/steps); time.sleep(.04)
    time.sleep(.3); inp.button(BTN_LEFT,False); time.sleep(.5)
import re
def xdisplay():
    m = re.search(r'public X11 display (:\d+)', open(f'{outdir}/mutter.log').read())
    return m.group(1) if m else ':2'
def xauth():
    fs = sorted(glob.glob(os.environ['XDG_RUNTIME_DIR']+'/.mutter-Xwaylandauth.*'), key=os.path.getmtime)
    return fs[-1] if fs else None
def run_app(argv, env_extra=None, wayland=True):
    env = dict(os.environ)
    env['XDG_CONFIG_HOME']=cfg
    if env_extra: env.update(env_extra)
    if wayland:
        env['WAYLAND_DISPLAY']='nm-0'; env.pop('DISPLAY',None)
    else:
        env.pop('WAYLAND_DISPLAY',None); env['DISPLAY']=xdisplay(); env['XAUTHORITY']=xauth() or ''
    return subprocess.Popen(argv, env=env, stdout=open(f'{outdir}/app.log','w'), stderr=subprocess.STDOUT)
try:
    ns = {'bus':bus,'dc':dc,'monitors':monitors,'Input':Input,'drag':drag,'run_app':run_app,'BTN_LEFT':BTN_LEFT,'outdir':outdir,'cfg':cfg,'disp':disp,'xdisplay':xdisplay,'xauth':xauth,'time':time,'subprocess':subprocess,'os':os,'json':json,'mut':mut}
    exec(open(sys.argv[1]).read(), ns)
finally:
    mut.terminate()
    try: mut.wait(5)
    except Exception: mut.kill()
