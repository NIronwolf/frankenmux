# X11 (XWayland, nested mutter): keyboard nav, Unicode text, detach to a 2nd monitor, fullscreen.
S=os.environ['S']; exec(open(f'{S}/common.py').read())
os.makedirs(f'{outdir}/shots',exist_ok=True)
time.sleep(3)
app = run_app([f'{S}/wipe-imgui',f'{S}/fx.mkv',f'{S}/fx.mkv'], {'FRANKENMUX_IMGUI_MODE':'viewports','FRANKENMUX_IMGUI_PLATFORM':'x11','FRANKENMUX_IMGUI_SHOT':f'{outdir}/shots'}, wayland=False)
waitfor(r'imgui: panel=Settings'); time.sleep(2)
xmove(700,500); time.sleep(1.5)
x,y,w,h = wpos('Settings'); print('Settings window', x,y,w,h)
# ---- Unicode text input in the file-path field
mark('click in the path field, select all, type non-Latin text')
xmove(x+130,y+53); time.sleep(.3); xd('click',1); time.sleep(.5)
xd('key','ctrl+a'); time.sleep(.3)
for ks in ['slash','m','U00DC','U00F1','slash','U65E5','U672C','U8A9E','slash','U041F','U0440','U0438','U0432','U0435','U0442','period','m','k','v']:
    xd('key','--delay','120',ks); time.sleep(.25)
time.sleep(1.0)
t=lastval(r'imgui: text="([^"]*)"'); print('text now:', t)
check('Unicode typed into path field (CJK, Cyrillic, Latin-1)', t is not None and '日本語' in t and 'Привет' in t and 'ñ' in t, repr(t))
print('text bytes:', lastval(r'imgui: text="[^"]*" bytes=([0-9a-f ]+)'))
# ---- keyboard navigation: Tab to the checkbox, Space toggles; Tab..Enter presses Apply
mark('keyboard nav: Tab -> checkbox, Space; further Tab to Apply, Enter')
xd('key','Tab'); time.sleep(.3); xd('key','space'); time.sleep(.6)
c=lastval(r'imgui: change checked=(\w+)'); check('Tab moves focus to the checkbox and Space toggles it', c=='true', c)
t0=lastval(r'imgui: text="([^"]*)"')
for k in ['Tab','Tab','Tab']: xd('key',k); time.sleep(.25)   # slider, combo, Apply
xd('key','Return'); time.sleep(.8)
t1=lastval(r'imgui: text="([^"]*)"')
check('Tab reaches Apply and Enter activates it (text gains "!")', t1 is not None and t1!=t0 and t1.endswith('!'), repr(t1))
xd('key','shift+Tab'); time.sleep(.3)
# ---- keyboard arbitration: with the pointer over the video, hotkeys still reach the player
mark('hotkey arbitration: pointer over video, Space must reach the player (title paused -> playing)')
def title():
    for (_,n,g) in xwindows():
        if 'PTS' in n: return n
t_before=title(); xmove(1000,620); time.sleep(.5); xd('key','space'); time.sleep(1.5); t_after=title()
print('title before:',t_before[:30],'| after:',t_after[:30])
check('Space reaches the player while a panel has nav focus (pointer over video)', t_before.startswith('paused') and t_after.startswith('playing'))
xd('key','space'); time.sleep(.8)
def netstate():
    out=[]
    for (w,n,g) in xwindows():
        if 'PTS' in n: out.append(xd('getwindowname',w)[:0]+subprocess.run(['xprop','-id',w,'_NET_WM_STATE'],env=xenv(),capture_output=True,text=True).stdout.strip())
    return out
print('net_wm_state before F:', netstate())
# ---- detach a panel to the second monitor
cx,cy,cw,ch = wpos('Components'); print('Components window', cx,cy,cw,ch)
mark('drag Components out of the main window onto the second monitor (x >= 1280)')
xdrag(cx+100,cy+9, 1280+400,300); time.sleep(1.5)
show_state('after detach to monitor 2')
cx2,cy2,_,_ = wpos('Components'); st=state(('Components',))['Components']
check('Components became its own viewport (not the main one)', st[5]=='false', 'inmain='+st[5])
check('Components window origin is on the second monitor (x >= 1280)', cx2>=1280, 'x=%s'%cx2)
print('X windows:', xwindows())
# ---- fullscreen main window while the detached panel is open
xmove(1000,620); time.sleep(.6)
before = [g for (_,n,g) in xwindows() if 'PTS' in n]
xd('key','f'); time.sleep(2.5)
after = [g for (_,n,g) in xwindows() if 'PTS' in n]
print('main window geometry before:', before); print('main window geometry after F:', after)
show_state('with main fullscreen')
st=state(('Components',))['Components']
check('detached Components still rendered after main went fullscreen', st[5]=='false' and int(st[8])>=2, 'viewports='+st[8])
cx3,cy3,cw3,ch3 = wpos('Components')
chk0 = len(re.findall(r'imgui: change checked', applog()))
xmove(cx3+60, cy3+60+0); 
# click the first 'Pick' checkbox in the Components table (right column)
xmove(cx3+cw3-35, cy3+77); time.sleep(.4); xd('click',1); time.sleep(.8)
chk1 = len(re.findall(r'imgui: change checked', applog()))
check('click inside the detached panel works while main is fullscreen', chk1>chk0, '%s -> %s changes'%(chk0,chk1))
print('net_wm_state after F:', netstate())
trig()
xd('key','f'); time.sleep(1.5)
app.terminate(); time.sleep(.5)
print('\n'.join([l for l in applog().splitlines() if any(k in l for k in ('GLFW error','X Error','panic','SIG'))][:5]))
