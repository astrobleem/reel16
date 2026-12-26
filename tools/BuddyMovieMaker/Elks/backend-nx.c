/* Reel16, native ELKS Nano-X output. GPL-3.0. */
#include "backend.h"
#include <nano-X.h>
#include <signal.h>
#include <string.h>
#include <unistd.h>
#include <sys/time.h>
#include <fcntl.h>

#define WIDTH 160
#define HEIGHT 100
#define BAND 4
#define WORDS (WIDTH / 16)
static unsigned char image[WIDTH / 2 * HEIGHT];
static GR_BITMAP masks[16][WORDS * BAND]; /* 1280 bytes, independent of movie length */
/* Avoid variable shifts in the packed-pixel loop on the 8086. */
static const unsigned color_bit[16]={
    1U,2U,4U,8U,16U,32U,64U,128U,
    256U,512U,1024U,2048U,4096U,8192U,16384U,32768U
};
static GR_WINDOW_ID win;
static GR_GC_ID gc,pair_gc;
static unsigned pair_fg=16,pair_bg=16;
/* Exclusive right word; zero right means no dirty pixels in the band. */
static unsigned char dirty_left[HEIGHT / BAND],dirty_right[HEIGHT / BAND];
static volatile int stopped;
static int connected, have_frame, painting, exposed;
static unsigned long next_poll;
struct screen_info screen_info;
const char *screen_error="cannot open Nano-X window";
static const GR_COLOR palette[16]={
    GR_RGB(0,0,0), GR_RGB(0,0,170), GR_RGB(0,170,0), GR_RGB(0,170,170),
    GR_RGB(170,0,0), GR_RGB(170,0,170), GR_RGB(170,85,0), GR_RGB(170,170,170),
    GR_RGB(85,85,85), GR_RGB(85,85,255), GR_RGB(85,255,85), GR_RGB(85,255,255),
    GR_RGB(255,85,85), GR_RGB(255,85,255), GR_RGB(255,255,85), GR_RGB(255,255,255)
};
unsigned long clock_ms(void)
{
    struct timeval tv;
    gettimeofday(&tv,0);
    return (unsigned long)tv.tv_sec*1000UL+(unsigned long)tv.tv_usec/1000UL;
}
static void stop_player(int sig) { (void)sig; stopped=1; }

static void events(void)
{
    GR_EVENT e;
    unsigned i;
    for(i=0;i<8;i++){
        GrGetNextEventTimeout(&e,GR_TIMEOUT_POLL);
        if(e.type==GR_EVENT_TYPE_NONE || e.type==GR_EVENT_TYPE_TIMEOUT)break;
        if(e.type==GR_EVENT_TYPE_EXPOSURE)exposed=1;
        if(e.type==GR_EVENT_TYPE_CLOSE_REQ ||
           (e.type==GR_EVENT_TYPE_KEY_DOWN && e.keystroke.ch==MWKEY_ESCAPE))stopped=1;
    }
}
/* Before the first frame starts the media clock, fence the asynchronous
 * window map/draw requests and drain the already queued events. Normal
 * runtime polling stays asynchronous; later exposures are never dropped. */
static void initial_sync(void)
{
    GR_WINDOW_INFO info;
    GR_EVENT e;
    unsigned i;
    GrGetWindowInfo(win,&info);
    for(i=0;i<32 && !stopped;i++){
        GrGetNextEventTimeout(&e,20);
        if(e.type==GR_EVENT_TYPE_NONE || e.type==GR_EVENT_TYPE_TIMEOUT)break;
        if(e.type==GR_EVENT_TYPE_EXPOSURE)exposed=1;
        if(e.type==GR_EVENT_TYPE_CLOSE_REQ ||
           (e.type==GR_EVENT_TYPE_KEY_DOWN && e.keystroke.ch==MWKEY_ESCAPE))stopped=1;
    }
}

/* A rectangle of identical palette pixels needs no monochrome mask.
 * Test only its selected word columns, not the untouched row margins. */
static int solid_color(const unsigned char *src,unsigned wide,unsigned *color)
{
    unsigned row,n,bytes=wide*8;
    unsigned char value=*src;
    if((value>>4)!=(value&15))return 0;
    for(row=0;row<BAND;row++){
        for(n=0;n<bytes;n++)if(src[n]!=value)return 0;
        if(row+1<BAND)src+=WIDTH/2;
    }
    *color=value&15;
    return 1;
}

/* The transparent GC leaves zero bits alone. Omit only contiguous empty
 * edge rows, keeping the original color order, width and word pitch. No
 * repacking, new mask allocation, or change to the opaque pair path.
 * Narrow one-word bands keep the existing direct submission. */
static int mask_row_used(const GR_BITMAP *row,unsigned wide)
{
    while(wide--)if(*row++)return 1;
    return 0;
}
static __attribute__((noinline)) void transparent_bitmap(unsigned col,unsigned left,
                                                        unsigned band,unsigned wide)
{
    GR_BITMAP *mask=masks[col];
    unsigned y=band*BAND,height=BAND;
    if(wide>1){
        GR_BITMAP *tail=mask+wide*(BAND-1);
        /* A color in used necessarily has at least one nonzero word. */
        while(height>1&&!mask_row_used(mask,wide)){
            mask+=wide;++y;--height;
        }
        while(height>1&&!mask_row_used(tail,wide)){
            tail-=wide;--height;
        }
    }
    GrBitmap(win,gc,left*16,y,wide*16,height,mask);
}

/* The stock ELKS server has no GrArea. Submit monochrome masks per color
 * through GrBitmap instead, not pixel-by-pixel client/server requests. */
static void paint(void)
{
    unsigned band,w,n,col,l,r,used,bit,left,wide,horizontal,words,skip,remaining,fg,bg,lb,rb;
    const unsigned char *src;
    if(exposed){
        memset(dirty_left,0,sizeof(dirty_left));
        memset(dirty_right,WORDS,sizeof(dirty_right));
        exposed=0;
    }
    for(band=0;band<HEIGHT/BAND && !stopped;band++){
        if(!dirty_right[band])continue;
        left=dirty_left[band];wide=dirty_right[band]-left;
        dirty_right[band]=0;used=0;
        src=image+band*(BAND*WIDTH/2)+left*8;
        if(solid_color(src,wide,&col)){
            GrSetGCForeground(gc,palette[col]);
            GrFillRect(win,gc,left*16,band*BAND,wide*16,BAND);
            goto band_done;
        }
        words=wide*BAND;horizontal=wide;skip=(WORDS-wide)*8;
        /* Repack the selected word columns for each of the four rows.
         * GrBitmap rows are still word-aligned and every pixel in the
         * rectangle is repainted, including new backgrounds. */
        for(w=0;w<words;w++){
            bit=0x8000U;
            for(n=0;n<8;n++){
                l=*src>>4;r=*src++ & 15;
                lb=color_bit[l];rb=color_bit[r];
                /* Clear only the active width of a mask that this band
                 * actually uses, once before its first bit. Unused masks
                 * are never submitted. Reinitialize used even across
                 * exposure and dirty-width changes. */
                if(!(used&lb)){
                    memset(masks[l],0,words*sizeof(GR_BITMAP));used|=lb;
                }
                if(!(used&rb)){
                    memset(masks[r],0,words*sizeof(GR_BITMAP));used|=rb;
                }
                masks[l][w]|=bit; masks[r][w]|=bit>>1;
                bit>>=2;
            }
            if(skip && !--horizontal){if(w+1<words)src+=skip;horizontal=wide;}
        }
        /* Exactly two colors are complements across the entire dirty
         * rectangle. One opaque bitmap replaces both transparent masks.
         * For any other palette cardinality keep the original draw path. */
        remaining=used&(used-1U);
        if(pair_gc && remaining && !(remaining&(remaining-1U))){
            for(bg=0;!(used&(1U<<bg));bg++){}
            for(fg=bg+1;!(remaining&(1U<<fg));fg++){}
            if(pair_fg!=fg){
                GrSetGCForeground(pair_gc,palette[fg]);pair_fg=fg;
            }
            if(pair_bg!=bg){
                GrSetGCBackground(pair_gc,palette[bg]);pair_bg=bg;
            }
            GrBitmap(win,pair_gc,left*16,band*BAND,wide*16,BAND,masks[fg]);
        }else for(col=0;col<16;col++)if(used&(1U<<col)){
            GrSetGCForeground(gc,palette[col]);
            transparent_bitmap(col,left,band,wide);
        }
band_done:
        if((band&3)==3)events();
    }
    GrFlush();
}
int stop_requested(void)
{
    unsigned long now;
    if(win && !stopped){
        now=clock_ms();
        if((long)(now-next_poll)>=0){events();next_poll=now+30;}
        if(!painting && exposed && have_frame && !stopped){
            painting=1;paint();painting=0;
        }
    }
    return stopped;
}
int screen_open(void)
{
    signal(SIGINT,stop_player);
    signal(SIGTERM,stop_player);
    if(GrOpen()<0){screen_error="Nano-X server unavailable";return 0;}
    connected=1;
    win=GrNewWindowEx(GR_WM_PROPS_APPWINDOW,"Reel16", GR_ROOT_WINDOW_ID,
                     40,40,WIDTH,HEIGHT,GR_RGB(0,0,0));
    gc=GrNewGC();
    if(!win||!gc){screen_close();return 0;}
    GrSetGCUseBackground(gc,GR_FALSE);
    pair_gc=GrNewGC();
    if(pair_gc)GrSetGCUseBackground(pair_gc,GR_TRUE);
    GrSelectEvents(win,GR_EVENT_MASK_EXPOSURE|GR_EVENT_MASK_CLOSE_REQ|GR_EVENT_MASK_KEY_DOWN);
    GrMapWindow(win);
    GrSetFocus(win);
    GrFlush();next_poll=clock_ms();
    return 1;
}
void screen_close(void)
{
    if(!connected)return;
    if(pair_gc)GrDestroyGC(pair_gc);
    pair_gc=0;pair_fg=16;pair_bg=16;
    if(gc)GrDestroyGC(gc);
    if(win)GrDestroyWindow(win);
    GrClose();connected=0;gc=0;win=0;
}
int frame_pump(void);
/* The existing comparison has already found a changed span. Mark its
 * copied range conservatively, without rescanning pixels. A span that
 * crosses a row boundary uses the whole band width. */
static void extend_dirty(unsigned band,unsigned cell,unsigned count)
{
    unsigned x,left,right;
    if(!dirty_left[band] && dirty_right[band]==WORDS)return;
    x=cell%(WIDTH/2);
    if(count>WIDTH/2-x){left=0;right=WORDS;}
    else{left=x>>3;right=(x+count+7)>>3;}
    if(!dirty_right[band] || left<dirty_left[band])dirty_left[band]=left;
    if(right>dirty_right[band])dirty_right[band]=right;
}
/* The fill-prefix scan uses AX=source, DX=count, CX=value on 8086.
 * It returns the first differing byte, including odd starts and tails. */
extern unsigned __attribute__((regparmcall)) equal_prefix(const unsigned char *,unsigned,unsigned);
/* Reverse compare only within the already changed fill span. The ASM leaves
 * DS and the direction flag alone, and never crosses the validated span. */
extern unsigned __attribute__((regparmcall)) equal_suffix(const unsigned char *,unsigned,unsigned);
static void write_cells(unsigned cell,unsigned count,unsigned char v,const unsigned char *src)
{
    unsigned n,b;
    while(count){
        b=cell/(BAND*WIDTH/2);n=(b+1)*(BAND*WIDTH/2)-cell;if(n>count)n=count;
        if(src){
            if(memcmp(image+cell,src,n)){
                if(!exposed && have_frame)extend_dirty(b,cell,n);
                memcpy(image+cell,src,n);
            }
            src+=n;
        }else{
            unsigned i;
            if(n>=8)i=equal_prefix(image+cell,n,v);
            else for(i=0;i<n;i++)if(image[cell+i]!=v)break;
            if(i!=n){
                unsigned changed=n-i;
                if(!exposed && have_frame){
                    /* A fill may have an equal suffix as well as a prefix.
                     * Trim only when it can avoid dirty expansion.  Full
                     * dirty bands and small/dense fills keep the old path. */
                    if(changed>=8 && (dirty_left[b]||dirty_right[b]!=WORDS) &&
                       image[cell+n-1]==v)
                        changed-=equal_suffix(image+cell+n,changed,v);
                    extend_dirty(b,cell+i,changed);
                }
                memset(image+cell+i,v,changed);
            }
        }
        cell+=n;count-=n;
    }
}
#include "walk.h"
int render_packet(const unsigned char *commands)
{
    int ok;
    unsigned i;
    painting=1;ok=walk_packet(commands);
    if(ok){
        if(!have_frame){
            /* The initial map exposure is satisfied by our full first
             * frame. Finish pending visible work before returning to the
             * caller that starts the clock and audio. */
            initial_sync();
            if(!stopped){
                exposed=1;have_frame=1;paint();
                initial_sync();
                for(i=0;i<3 && exposed && !stopped;i++){
                    paint();initial_sync();
                }
            }
        }else paint();
    }
    painting=0;return ok&&!stopped;
}
int snapshot(const char *path)
{
    int fd,ok;
    if(!path)return 1;
    fd=open(path,O_WRONLY|O_CREAT|O_TRUNC,0644);if(fd<0)return 0;
    ok=write(fd,image,sizeof(image))==(int)sizeof(image);
    return close(fd)==0&&ok;
}
