/* Reel16, native ELKS Nano-X output. GPL-3.0. */
#include "backend.h"
#include <nano-X.h>
#include <signal.h>
#include <string.h>
#include <unistd.h>
#include <sys/time.h>
#include <fcntl.h>
#include <errno.h>
#include <stdlib.h>
#include <sys/wait.h>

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
static int nx_fd=-1, have_frame, painting, exposed;
static int chooser, open_requested;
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
int screen_connection(void) { return nx_fd; }

static void events(void)
{
    GR_EVENT e;
    unsigned i;
    for(i=0;i<8;i++){
        GrGetNextEventTimeout(&e,GR_TIMEOUT_POLL);
        if(e.type==GR_EVENT_TYPE_NONE || e.type==GR_EVENT_TYPE_TIMEOUT)break;
        if(e.type==GR_EVENT_TYPE_EXPOSURE)exposed=1;
        if(chooser && ((e.type==GR_EVENT_TYPE_BUTTON_DOWN &&
           (e.button.changebuttons&GR_BUTTON_L) && e.button.x<80 &&
           e.button.y>=15 && e.button.y<=36) ||
           (e.type==GR_EVENT_TYPE_KEY_DOWN &&
            ((e.keystroke.ch=='o' && (e.keystroke.modifiers&MWKMOD_CTRL)) ||
              e.keystroke.ch==15))))
            open_requested=1;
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
    if(nx_fd>=0)return 1;
    nx_fd=GrOpen();
    if(nx_fd<0){screen_error="Nano-X server unavailable";return 0;}
    win=GrNewWindowEx(GR_WM_PROPS_APPWINDOW,"Reel16", GR_ROOT_WINDOW_ID,
                     40,40,WIDTH,HEIGHT,GR_RGB(0,0,0));
    gc=GrNewGC();
    if(!win||!gc){screen_close();return 0;}
    GrSetGCUseBackground(gc,GR_FALSE);
    GrSelectEvents(win,GR_EVENT_MASK_EXPOSURE|GR_EVENT_MASK_CLOSE_REQ|GR_EVENT_MASK_KEY_DOWN|
                   (chooser?GR_EVENT_MASK_BUTTON_DOWN:0));
    GrMapWindow(win);
    GrSetFocus(win);
    GrFlush();next_poll=clock_ms();
    return 1;
}
void screen_close(void)
{
    if(nx_fd<0)return;
    if(gc)GrDestroyGC(gc);
    if(win)GrDestroyWindow(win);
    GrClose();nx_fd=-1;gc=0;win=0;
}
/* Toncho's nxselect has no arguments: it uses the current directory and
 * prints one newline-terminated path, or [] to cancel. A pipe keeps the
 * path out of the shell and lets us keep processing Nano-X events. */
static int open_picker(int p[2])
{
    int child;
    if(pipe(p)<0)return -1;
    /* ELKS pipes lack a select callback and may report false readiness. */
    if(fcntl(p[0],F_SETFL,O_NONBLOCK)<0){
        close(p[0]);close(p[1]);return -1;
    }
    child=vfork();
    if(!child){
        close(p[0]);close(nx_fd);
        /* ELKS dup2 is F_DUPFD; release stdout so it lands on fd 1. */
        if(p[1]!=STDOUT_FILENO){
            close(STDOUT_FILENO);
            if(dup2(p[1],STDOUT_FILENO)!=STDOUT_FILENO)_exit(127);
            close(p[1]);
        }
        execl("/bin/nxselect","nxselect","--ext","r16",(char *)0);
        execl("/usr/bin/nxselect","nxselect","--ext","r16",(char *)0);
        _exit(127);
    }
    close(p[1]);
    if(child<0)close(p[0]);
    return child;
}

static void picker_prompt(const char *message)
{
    static const char title[]="[ Open... ]  Ctrl+O";
    GrSetGCForeground(gc,GR_RGB(0,0,0));
    GrFillRect(win,gc,0,0,WIDTH,HEIGHT);
    GrSetGCForeground(gc,GR_RGB(255,255,255));
    GrText(win,gc,8,32,(void *)title,sizeof(title)-1,GR_TFASCII);
    GrText(win,gc,8,54,(void *)message,strlen(message),GR_TFASCII);
    GrFlush();
}

int choose_movie(char *path,unsigned cap)
{
    const char *message="Choose a movie";
    int p[2],fd=-1,bad=0,status=0,ended=0,n,i;
    unsigned len=0;
    int child=-1,w;
    unsigned char data[32],ch;
    chooser=1;
    if(!screen_open())return -1;
    for(;;){
        events();
        if(stopped)break;
        if(open_requested){
            open_requested=0;
            if(child<0){
                child=open_picker(p);
                if(child<0)message="Cannot start picker";
                else {
                    fd=p[0];len=0;bad=0;ended=0;
                    message="Selecting movie...";
                }
                exposed=1;
            }
        }
        if(fd>=0){
            n=read(fd,data,sizeof(data));
            for(i=0;i<n;i++){
                ch=data[i];
                if(ended)bad=1;
                else if(ch=='\n')ended=1;
                else if(ch<32 || ch==127 || len+1>=cap)bad=1;
                else path[len++]=ch;
            }
            if(n==0 || (n<0 && errno!=EAGAIN && errno!=EWOULDBLOCK && errno!=EINTR)){
                if(n<0)bad=1;
                close(fd);fd=-1;
            }
        }
        if(child>=0 && fd<0){
            w=waitpid(child,&status,WNOHANG);
            if(w>0 || (w<0 && errno!=EINTR)){
                child=-1;
                path[len]=0;
                if(w<0 || !WIFEXITED(status) || WEXITSTATUS(status)!=0)
                    message="nxselect unavailable";
                else if(!bad && ended && path[0]=='/'){
                    chooser=0;
                    GrSelectEvents(win,GR_EVENT_MASK_EXPOSURE|GR_EVENT_MASK_CLOSE_REQ|
                                         GR_EVENT_MASK_KEY_DOWN);
                    GrSetFocus(win);
                    return 1;
                }else if(!bad && ended && !strcmp(path,"[]"))
                    message="Choose a movie";
                else message="Invalid picker result";
                exposed=1;
            }
        }
        if(exposed){exposed=0;picker_prompt(message);}
        usleep(30000UL);
    }
    if(child>=0){
        kill(child,SIGKILL);
        do w=waitpid(child,&status,0);while(w<0 && errno==EINTR);
    }
    if(fd>=0)close(fd);
    return 0;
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
