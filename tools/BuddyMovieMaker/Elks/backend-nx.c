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
static GR_WINDOW_ID win;
static GR_GC_ID gc;
static unsigned char dirty[HEIGHT / BAND];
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
/* The stock ELKS server has no GrArea. Submit monochrome masks per color
 * through GrBitmap instead, not pixel-by-pixel client/server requests. */
static void paint(void)
{
    unsigned band,w,n,col,l,r,used,bit; const unsigned char *src;
    if(exposed){memset(dirty,1,sizeof(dirty)); exposed=0;}
    for(band=0;band<HEIGHT/BAND && !stopped;band++){
        if(!dirty[band])continue;
        dirty[band]=0;used=0;src=image+band*(BAND*WIDTH/2);
        memset(masks,0,sizeof(masks));
        for(w=0;w<WORDS*BAND;w++){
            bit=0x8000U;
            for(n=0;n<8;n++){
                l=*src>>4;r=*src++ & 15;
                masks[l][w]|=bit; masks[r][w]|=bit>>1;
                used|=(1U<<l)|(1U<<r);bit>>=2;
            }
        }
        for(col=0;col<16;col++)if(used&(1U<<col)){
            GrSetGCForeground(gc,palette[col]);
            GrBitmap(win,gc,0,band*BAND,WIDTH,BAND,masks[col]);
        }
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
    GrSelectEvents(win,GR_EVENT_MASK_EXPOSURE|GR_EVENT_MASK_CLOSE_REQ|GR_EVENT_MASK_KEY_DOWN);
    GrMapWindow(win);
    GrSetFocus(win);
    GrFlush();next_poll=clock_ms();
    return 1;
}
void screen_close(void)
{
    if(!connected)return;
    if(gc)GrDestroyGC(gc);
    if(win)GrDestroyWindow(win);
    GrClose();connected=0;gc=0;win=0;
}
int frame_pump(void);
static void write_cells(unsigned cell,unsigned count,unsigned char v,const unsigned char *src)
{
    unsigned n,b;
    while(count){
        b=cell/(BAND*WIDTH/2);n=(b+1)*(BAND*WIDTH/2)-cell;if(n>count)n=count;
        if(src){
            if(memcmp(image+cell,src,n)){memcpy(image+cell,src,n);dirty[b]=1;}
            src+=n;
        }else{
            /* Compare the whole span, not just its first cell. */
            unsigned i;for(i=0;i<n;i++)if(image[cell+i]!=v)break;
            if(i!=n){memset(image+cell+i,v,n-i);dirty[b]=1;}
        }
        cell+=n;count-=n;
    }
}
#include "walk.h"
int render_packet(const unsigned char *commands)
{
    int ok;
    painting=1;ok=walk_packet(commands);
    if(ok){if(!have_frame)exposed=1;have_frame=1;paint();}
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
