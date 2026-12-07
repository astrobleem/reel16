/* Original ELKS console/file-independent display backend. GPL-3.0.
 * Lifecycle follows our elks-w16/ELKSWeb stock-console backends. */
#include "backend.h"
#include <unistd.h>
#include <fcntl.h>
#include <termios.h>
#include <signal.h>
#include <sys/ioctl.h>
#include <sys/time.h>
#include <linuxmt/ntty.h>
#include <linuxmt/mem.h>
#include <arch/param.h>
#include <malloc.h>
#include <string.h>

typedef volatile unsigned char __far *far_bytes;
#define FAR(seg,off) ((far_bytes)(((unsigned long)(seg)<<16)|(unsigned)(off)))
static far_bytes video=FAR(0xb800,0);
static int console=-1,locked,raw,term_saved,changed;
static unsigned ctrl;
static volatile unsigned __far *ticks;
static int clock_checked;
static int vga;
static unsigned pairs[16];
#ifdef REEL16_DIRECT_VGA
static unsigned char packed_frame[8000], text_page[4000];
static unsigned char *extra_frame, *movie_pixels=packed_frame;
static const unsigned char *previous;
static unsigned long expanded_pair[256];
static unsigned text_offset, text_cursor[2];
static unsigned char text_saved, text_page_num;
#ifdef REEL16_VGA_REPEAT
static int repeat_rows;
#ifdef REEL16_VGA_WIDE
extern int vga_wide_cpu(void);
static int wide_rows;
#endif
#endif
#endif
static unsigned long input_at=~0UL;
static volatile int stopped;
static struct termios saved;
struct screen_info screen_info;
const char *screen_error="";

static unsigned bios(unsigned ax,unsigned *out)
{
    unsigned bx=out?*out:0;
    __asm__ volatile("push %%ds\n\tpush %%es\n\tpush %%bp\n\tpush %%si\n\tpush %%di\n\t"
        "int $0x10\n\tpop %%di\n\tpop %%si\n\tpop %%bp\n\tpop %%es\n\tpop %%ds"
        : "+a"(ax), "+b"(bx) : : "cx","dx","cc","memory");
    if(out)*out=bx;
    return ax;
}
#ifdef REEL16_DIRECT_VGA
static int real_mode(void)
{
    unsigned flags, msw;
    __asm__ volatile("pushf; pop %0" : "=r"(flags));
    /* 8086/8088 and 80186 read bits 12..15 as ones. Do not execute
     * the 286+ SMSW on those CPUs. Do not invoke VGA BIOS in PM. */
    if((flags&0xf000u)==0xf000u)return 0;
    __asm__ volatile(".byte 0x0f,0x01,0xe0" : "=a"(msw));
    return !(msw&1);
}
static void bios_cursor(unsigned ax,unsigned bx,unsigned *cx,unsigned *dx)
{
    unsigned c=*cx,d=*dx;
    __asm__ volatile("push %%ds; push %%es; push %%bp; push %%si; push %%di; "
        "int $0x10; pop %%di; pop %%si; pop %%bp; pop %%es; pop %%ds"
        : "+a"(ax),"+b"(bx),"+c"(c),"+d"(d) : : "cc","memory");
    *cx=c;*dx=d;
}
#endif
static void outbyte(unsigned port,unsigned char value)
{__asm__ volatile("out %%al,%%dx" : : "a"(value),"d"(port) : "memory");}
static unsigned char inbyte(unsigned port)
{
    unsigned char v;
    __asm__ volatile("in %%dx,%%al" : "=a"(v) : "d"(port) : "memory");
    return v;
}
static unsigned crt(unsigned index)
{outbyte(0x3d4,(unsigned char)index);return inbyte(0x3d5);}
static void reg(unsigned index,unsigned value)
{
    unsigned pair=index|(value<<8);
    __asm__ volatile("out %%ax,%%dx" : : "a"(pair),"d"(0x3d4) : "memory");
}
static void on_signal(int sig) {(void)sig;stopped=1;}
unsigned long clock_ms(void)
{
    struct timeval t;
    unsigned ds,off,hi,lo;int fd;
    if(!clock_checked){
        clock_checked=1;fd=open("/dev/kmem",O_RDONLY);
        if(fd>=0){
            if(!ioctl(fd,MEM_GETDS,&ds)&&!ioctl(fd,MEM_GETJIFFADDR,&off))
                ticks=(volatile unsigned __far *)(((unsigned long)ds<<16)|off);
            close(fd);
        }
    }
    if(ticks){
        /* Stock ELKS exposes a read-only jiffies address. High/low/high
         * avoids tearing without masking the timer interrupt. */
        do{hi=ticks[1];lo=ticks[0];}while(hi!=ticks[1]);
        return (((unsigned long)hi<<16)|lo)*(1000/HZ);
    }
    gettimeofday(&t,0);
    return (unsigned long)t.tv_sec*1000UL+(unsigned long)t.tv_usec/1000UL;
}
static void drain(void)
{
    unsigned char bytes[16];unsigned tries=16;
    while(tries--&&read(console,bytes,sizeof(bytes))>0){}
}
int stop_requested(void)
{
    unsigned char bytes[16];int n,i;unsigned long now;
    if(console<0||stopped)return stopped!=0;
    /* Retry at the next stock kernel tick, rather than spending a system
     * call on every sub-millisecond render chunk. Signals stay immediate. */
    now=clock_ms();if(now==input_at)return 0;input_at=now;
    n=read(console,bytes,sizeof(bytes));
    for(i=0;i<n;i++){
        unsigned b=bytes[i];
        if(raw){
            if(b==0x1d)ctrl=1;else if(b==0x9d)ctrl=0;
            if(b==1||b==0x39||(ctrl&&b==0x2e))stopped=1;
        }else if(b==27||b==3||b==32)stopped=1;
    }
    return stopped!=0;
}
int screen_open(void)
{
    static const unsigned char regs[16]={113,80,90,10,127,6,100,112,2,1,32,0,0,BUDDY_CGA_START/2,0,0};
    struct termios term;unsigned bx=0,ax,i;
#ifdef REEL16_DIRECT_VGA
    screen_error="direct VGA requires real mode on a 286 or newer";
    if(!real_mode())return 0;
#endif
    screen_error="local console unavailable";
    console=open("/dev/tty1",O_RDWR|O_NONBLOCK);
    if(console<0)return 0;
    if(tcgetattr(console,&saved)<0)goto bad;
    term_saved=1;
    screen_error="console graphics ownership unavailable";
    if(ioctl(console,DCGET_GRAPH,(void *)0)<0)goto bad;
    locked=1;
    screen_info.old_mode=bios(0x0f00,0)&0x7f;
    screen_info.old_rows=crt(6);
    screen_error="fullscreen playback requires initial BIOS text mode 3";
    if(screen_info.old_mode!=3)goto bad;
    ax=bios(0x1a00,&bx);
    if((ax&255)==0x1a){
        unsigned adapter=bx&255;
        vga=adapter==7||adapter==8;
        screen_error="requires CGA, Tandy CGA-compatible video, or BIOS VGA";
        if(!vga&&adapter!=2)goto bad;
    }
    if(!vga){
        bx=0xff10;bios(0x1200,&bx);
        if(!(bx&0xff00)&&(bx&255)<=3)goto bad; /* EGA */
    }
    screen_error="PCjr shared-memory layout is unsupported";
    if(*FAR(0xfc00,0)!=0x21&&*FAR(0xf000,0xfffe)==0xfd)goto bad;
    if(*FAR(0xfc00,0)==0x21){
        /* Stock ELKS uses INT12 at boot. Keep Tandy's existing 16K text
         * page; never switch to 32K mode 9 after those pages became live. */
        screen_info.bios_kb=*FAR(0x40,0x13)|((unsigned)*FAR(0x40,0x14)<<8);
        screen_error="Tandy CGA100 requires BIOS-reserved top 16K (INT12 <= 624K)";
        if(screen_info.bios_kb>624||screen_info.bios_kb<128)goto bad;
    }
#ifdef REEL16_DIRECT_VGA
    screen_error="VGA required for direct Reel16";
    if(!vga)goto bad;
    text_offset=*FAR(0x40,0x4e)|((unsigned)*FAR(0x40,0x4f)<<8);
    text_page_num=*FAR(0x40,0x62);
    screen_error="unsupported VGA text page";
    if((text_offset&1)||text_offset>0x8000-sizeof(text_page)||text_page_num>7||
       *FAR(0x40,0x84)!=24)goto bad;
    for(i=0;i<sizeof(text_page);i++)text_page[i]=video[text_offset+i];
    bios_cursor(0x0300,(unsigned)text_page_num<<8,&text_cursor[0],&text_cursor[1]);
    text_saved=1;
#endif
    term=saved;
    term.c_lflag&=~(ECHO|ECHONL|ICANON|ISIG|IEXTEN);
    term.c_iflag&=~(ICRNL|INLCR|IGNCR|ISTRIP|IXON|IXOFF|BRKINT);
    term.c_cc[VMIN]=0;term.c_cc[VTIME]=0;
    screen_error="console input mode unavailable";
    if(tcsetattr(console,TCSAFLUSH,&term)<0)goto bad;
    drain();
    if(ioctl(console,DCSET_KRAW,(void *)0)>=0)raw=1;
    signal(SIGINT,on_signal);signal(SIGTERM,on_signal);signal(SIGHUP,on_signal);
    changed=1;
    if(vga){
        bios(0x13,0);
        screen_error="VGA BIOS mode 13h unavailable";
        if((bios(0x0f00,0)&0x7f)!=0x13)goto bad;
        video=FAR(0xa000,0);
        /* Explicit standard RGBI DAC; do not rely on a BIOS palette. */
        outbyte(0x3c8,0);
        for(i=0;i<16;i++){
            unsigned bright=(i&8)?21:0;
            unsigned red=((i&4)?42:0)+bright;
            unsigned green=((i&2)?42:0)+bright;
            unsigned blue=((i&1)?42:0)+bright;
            if(i==6)green=21;
            outbyte(0x3c9,(unsigned char)red);
            outbyte(0x3c9,(unsigned char)green);
            outbyte(0x3c9,(unsigned char)blue);
            pairs[i]=i|(i<<8);
        }
#ifdef REEL16_DIRECT_VGA
        for(i=0;i<256;i++)
            expanded_pair[i]=pairs[i>>4]|((unsigned long)pairs[i&15]<<16);
        /* Use the original full redraw if a second packed frame will not fit. */
        extra_frame=malloc(sizeof(packed_frame));
        movie_pixels=packed_frame;
        previous=0;
#endif
        screen_info.installed_mode=0x13;
        screen_info.installed_rows=crt(6);
        screen_info.installed_scanline=crt(9);
#ifdef REEL16_VGA_REPEAT
        /* Standard BIOS mode 13h already repeats each 320-byte row twice.
         * Retain frame timing and double just the scan-line repetition. */
        if(screen_info.installed_scanline==0x41u){
            reg(9,0x43u);
            repeat_rows=crt(9)==0x43u;
            if(!repeat_rows)reg(9,0x41u);
            screen_info.installed_scanline=crt(9);
#ifdef REEL16_VGA_WIDE
            wide_rows=repeat_rows && vga_wide_cpu();
            screen_info.wide_vga=wide_rows;
#endif
        }
#endif
        screen_error="";return 1;
    }
    bios(3,0);
    outbyte(0x3d8,1);
    for(i=0;i<16;i++)reg(i,regs[i]);
    *FAR(0x40,0x65)=9;
    outbyte(0x3d9,0);
    fill_cells(0,8000,0);
    outbyte(0x3d8,9);
    screen_info.installed_mode=3;
    /* Start-address readback is not portable on 6845 variants. Report
     * the programmed offset; native framebuffer captures verify the view. */
    screen_info.viewport_word=BUDDY_CGA_START/2;
    screen_info.installed_rows=crt(6);
    screen_info.installed_scanline=crt(9);
    screen_error="";return 1;
bad:
    screen_close();return 0;
}
void screen_close(void)
{
    if(console<0)return;
    if(raw){if(ioctl(console,DCREL_KRAW,(void *)0)<0)screen_info.release_error=1;raw=0;}
    drain();
#ifdef REEL16_DIRECT_VGA
    free(extra_frame);extra_frame=0;movie_pixels=packed_frame;previous=0;
#endif
    if(changed){
        bios(screen_info.old_mode,0);changed=0;
        screen_info.restored_mode=bios(0x0f00,0)&0x7f;
        screen_info.restored_rows=crt(6);
#ifdef REEL16_DIRECT_VGA
        if(screen_info.restored_mode!=3)screen_info.release_error=1;
        if(text_saved&&screen_info.restored_mode==3){
            unsigned i, c=text_cursor[0], d=text_cursor[1];
            for(i=0;i<sizeof(text_page);i++)*FAR(0xb800,text_offset+i)=text_page[i];
            bios(0x0500|text_page_num,0);
            bios_cursor(0x0100,0,&c,&d);
            c=text_cursor[0];d=text_cursor[1];
            bios_cursor(0x0200,(unsigned)text_page_num<<8,&c,&d);
        }
#endif
    }
    if(locked){if(ioctl(console,DCREL_GRAPH,(void *)0)<0)screen_info.release_error=1;locked=0;}
    if(term_saved){if(tcsetattr(console,TCSAFLUSH,&saved)<0)screen_info.release_error=1;term_saved=0;}
    close(console);console=-1;
}
/* Same 160x100 pixels, doubled to 320x200 in VGA's separate framebuffer.
 * WZR1 high nibble is left, low nibble right; input bytes never change. */
#ifndef REEL16_DIRECT_VGA
static void vga_cells(unsigned cell,unsigned count,unsigned char value,const unsigned char *source)
{
    unsigned row,x,n,off,off2,i,left,right;unsigned char byte;
    while(count){
        row=cell/80;x=cell%80;n=80-x;if(n>count)n=count;
        off=row*640+x*4;off2=off+320;
        for(i=0;i<n;i++){
            byte=source?*source++:value;left=pairs[byte>>4];right=pairs[byte&15];
            *(volatile unsigned __far *)(video+off)=left;
            *(volatile unsigned __far *)(video+off+2)=right;
            *(volatile unsigned __far *)(video+off2)=left;
            *(volatile unsigned __far *)(video+off2+2)=right;
            off+=4;off2+=4;
        }
        cell+=n;count-=n;
    }
}
#endif
int render_cga_packet(const unsigned char *commands);
int frame_pump(void);
#ifdef REEL16_DIRECT_VGA
/* The command walker has already bounded both pointers and the service
 * budget. Use near strings directly instead of a libc call for each run;
 * the packed frame stays in DS and the caller's ES is restored. */
static inline __attribute__((always_inline)) void
buffered_cells(unsigned cell,unsigned count,unsigned char value,const unsigned char *source)
{
    unsigned char *dest=movie_pixels+cell;
    if(source){
        __asm__ volatile("push %%es; push %%ds; pop %%es; cld; shr $1,%%cx; "
                         "rep movsw; adc %%cx,%%cx; rep movsb; pop %%es"
            : "+S"(source), "+D"(dest), "+c"(count) : : "cc", "memory");
    }else{
        unsigned v=value;
        __asm__ volatile("push %%es; push %%ds; pop %%es; cld; mov %%al,%%ah; "
                         "shr $1,%%cx; rep stosw; adc %%cx,%%cx; rep stosb; pop %%es"
            : "+a"(v), "+D"(dest), "+c"(count) : : "cc", "memory");
    }
}
#define write_cells buffered_cells
#else
#define write_cells vga_cells
#endif
#include "walk.h"
#ifdef REEL16_DIRECT_VGA
extern void vga_rows(const unsigned char *src, const unsigned long *lut,
                     unsigned vram_offset);
extern void vga_compare_rows(const unsigned char *src, const unsigned long *lut,
                             unsigned vram_offset, const unsigned char *shadow);
#ifdef REEL16_VGA_REPEAT
extern void vga_rows_once(const unsigned char *,const unsigned long *,unsigned);
extern void vga_compare_rows_once(const unsigned char *,const unsigned long *,unsigned,const unsigned char *);
#endif
#ifdef REEL16_VGA_WIDE
extern void vga_rows_wide(const unsigned char *,const unsigned long *,unsigned);
extern void vga_compare_rows_wide(const unsigned char *,const unsigned long *,unsigned,const unsigned char *);
#endif
int screen_probe_ack(void){return screen_info.installed_mode==0x13;}
#endif
int render_packet(const unsigned char *commands)
{
#ifdef REEL16_DIRECT_VGA
    unsigned y,off=0, same=0, step=640;
#ifdef REEL16_VGA_REPEAT
    if(repeat_rows)step=320;
#endif
    const unsigned char *src=movie_pixels,*shadow=0;
    if(!walk_packet(commands))return 0;
    /* Sample across both axes. This only selects the algorithm, never
     * guesses which pixels changed. Avoid compare overhead on scene cuts. */
    if(previous){
        for(y=0;y<sizeof(packed_frame);y+=79)
            same+=src[y]==previous[y];
        if(same>=51)shadow=previous;
    }
    for(y=0;y<100;y++,off+=step){
        if(shadow){
#ifdef REEL16_VGA_REPEAT
#ifdef REEL16_VGA_WIDE
            if(wide_rows)vga_compare_rows_wide(src,expanded_pair,off,shadow);
            else
#endif
            if(repeat_rows)vga_compare_rows_once(src,expanded_pair,off,shadow);
            else
#endif
                vga_compare_rows(src,expanded_pair,off,shadow);
            shadow+=80;
        }else {
#ifdef REEL16_VGA_REPEAT
#ifdef REEL16_VGA_WIDE
            if(wide_rows)vga_rows_wide(src,expanded_pair,off);
            else
#endif
            if(repeat_rows)vga_rows_once(src,expanded_pair,off);
            else
#endif
                vga_rows(src,expanded_pair,off);
        }
        src+=80;
        if((y&15)==15 && !frame_pump())return 0;
    }
    if(extra_frame){
        previous=movie_pixels;
        movie_pixels=movie_pixels==packed_frame?extra_frame:packed_frame;
    }
    return 1;
#else
    if(!vga)return render_cga_packet(commands);
    return walk_packet(commands);
#endif
}
void fill_cells(unsigned cell,unsigned count,unsigned char value)
{
    unsigned off=BUDDY_CGA_START+cell*2,word=0xde|((unsigned)value<<8);
    __asm__ volatile("push %%es\n\tmov %%dx,%%es\n\tcld\n\trep stosw\n\tpop %%es"
        : "+D"(off),"+c"(count) : "a"(word),"d"(0xb800) : "cc","memory");
}
void copy_cells(unsigned cell,unsigned count,const unsigned char *source)
{
    unsigned off=BUDDY_CGA_START+cell*2+1;
    while(count--){video[off]=*source++;off+=2;}
}
int snapshot(const char *path)
{
    unsigned char buf[512];unsigned off=0,i,n;int fd,got;
    if(!path)return 1;
    fd=open(path,O_WRONLY|O_CREAT|O_TRUNC,0644);
    if(fd<0)return 0;
    while(off<(vga?64000U:16000U)){
        n=(vga?64000U:16000U)-off;if(n>sizeof(buf))n=sizeof(buf);
        for(i=0;i<n;i++){
            unsigned at=off+i;
#ifdef REEL16_VGA_REPEAT
            if(vga&&repeat_rows)at=(at/640)*320+at%320;
#endif
            buf[i]=video[at+(vga?0:BUDDY_CGA_START)];
        }
        got=write(fd,buf,n);
        if(got!=(int)n){close(fd);return 0;}
        off+=n;
    }
    return close(fd)==0;
}
