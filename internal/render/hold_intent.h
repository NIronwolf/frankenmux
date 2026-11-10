// SPDX-License-Identifier: GPL-3.0-or-later
#ifndef FRANKENMUX_HOLD_INTENT_H
#define FRANKENMUX_HOLD_INTENT_H
// Main-owner callback state. Repeats and modifier changes cannot retarget a press.
typedef struct { unsigned long generation; int down, side, tap; double pressed, released; } hold_intent;
static hold_intent forward_hold;
// Independent press FIFO: repeat saturation cannot consume tap capacity.
static unsigned long forward_generations[256], forward_dispatched;
static int forward_taps[256], forward_head, forward_tail, forward_overflow;
static int forward_dequeue(void) {
 if(forward_head==forward_tail) return 0;
 int key=forward_taps[forward_head];forward_dispatched=forward_generations[forward_head];forward_head=(forward_head+1)%256;return key;
}
static void forward_event(int action,int mods,double now) {
 if (action==0) {forward_hold.down=0; forward_hold.released=now; return;}
 if (action!=1 || forward_hold.down) return;
 forward_hold.generation++; forward_hold.down=1;
 forward_hold.side=!!(mods&1); forward_hold.tap=46|(forward_hold.side<<16);
 forward_hold.pressed=now;
 int next=(forward_tail+1)%256;
 if(next==forward_head) forward_overflow=1;
 else {forward_taps[forward_tail]=forward_hold.tap;forward_generations[forward_tail]=forward_hold.generation;forward_tail=next;}
}
static void forward_clear(void) {forward_hold.down=0;forward_hold.tap=0;forward_head=forward_tail=0;}
#endif
