/* ELKS /dev/dsp playback. The worker can block on DMA without blocking
 * Nano-X. Fork before GrOpen, so the child never inherits its connection. */
#include "backend.h"
#include "sound.h"
#include "reelhttp.h"
#include <string.h>
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdint.h>
#include <stdlib.h>
#include <unistd.h>
#include <sys/audio.h>
#include <sys/ioctl.h>
#include <sys/select.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <sys/wait.h>

#define RATE (SOUND_SAMPLES_PER_MS * 1000U)
#define MAXBLOCK 4096
static volatile int stopped;
static int worker=-1;
static int gate=-1,ready=-1;

static void stop_sound(int sig) { (void)sig; stopped=1; }
static void close_fd(int *fd) { if(*fd>=0){close(*fd);*fd=-1;} }

static int audio_service(void) { return !stopped; }
static int read_block(int fd,unsigned char *pcm_block,unsigned count,int network)
{
    unsigned done=0;
    while(done<count && !stopped){
        int n=network?reel_http_read(fd,pcm_block+done,count-done,audio_service):read(fd,pcm_block+done,count-done);
        if(n<0 && errno==EINTR)continue;
        if(n<=0)return 0;
        done+=n;
    }
    return done==count;
}

static void feed(int pcm,int dsp,int start,int notice,unsigned block,unsigned long left,int network)
{
    unsigned char *pcm_block=0;
    pid_t parent=getppid();
    char go;
    unsigned count;
    unsigned long tick;
    audio_errinfo stats;
    int failed=1,first=1;
    signal(SIGTERM,stop_sound);
    if(read(start,&go,1)!=1 || stopped)goto done;
    close_fd(&start);
    pcm_block=malloc(block);
    if(!pcm_block)goto done;
    while(left && !stopped && getppid()==parent){
        count=left<block?(unsigned)left:block;
        if(!read_block(pcm,pcm_block,count,network)||stopped)goto done;
        /* Beginning of the first submission is the common playback epoch.
         * On an idle DSP, its write primes DMA and returns immediately. */
        if(first)tick=clock_ms();
        if(write(dsp,pcm_block,count)!=(int)count || stopped)goto done;
        if(first){
            if(write(notice,&tick,sizeof(tick))!=(int)sizeof(tick))goto done;
            close_fd(&notice);
            first=0;
        }
        left-=count;
    }
    if(!left && !stopped && ioctl(dsp,SNDCTL_DSP_SYNC,0)>=0 &&
       ioctl(dsp,SNDCTL_DSP_GETERROR,&stats)>=0 && !stats.play_underruns)
        failed=0;
done:
    /* RESET, not just close: the stock driver otherwise drains the queued
     * half-second blocks on cancellation. */
    if(failed || stopped)ioctl(dsp,SNDCTL_DSP_RESET,0);
    close_fd(&start);close_fd(&notice);close(dsp);close(pcm);free(pcm_block);
    exit(failed && !stopped);
}

const char *sound_open(const char *path,unsigned long duration,int movie_fd,unsigned long offset)
{
    const char *error="cannot open PCM soundtrack";
    unsigned long length=duration*SOUND_SAMPLES_PER_MS;
    struct stat info,movie;
    int start[2]={-1,-1},notice[2]={-1,-1};
    int network=offset && !strncmp(path,"http://",7);
    int pcm=-1,dsp=-1;
    unsigned long total=0;
    int32_t value;
    if(network){
        pcm=reel_http_open(path,offset,&total);
        if(pcm<0)return "could not open elksTV PCM byte range";
        if(total!=offset+length){close(pcm);return "incorrect elksTV PCM length";}
    }else{
        pcm=open(path,O_RDONLY);
        if(pcm<0)return error;
    }
    error="PCM must be 8000 Hz unsigned mono with matching movie duration";
    if(!network && (fstat(pcm,&info)<0 || !S_ISREG(info.st_mode) || info.st_size<0 ||
       offset>(unsigned long)info.st_size || (unsigned long)info.st_size-offset!=length))
        goto cleanup;
    if(offset&&!network){
        /* open(), not dup(): the forked reader needs a separate file
         * position even though both streams live in the same inode. */
        error="cannot position embedded PCM soundtrack";
        if(fstat(movie_fd,&movie)<0 || movie.st_dev!=info.st_dev ||
           movie.st_ino!=info.st_ino || lseek(pcm,(long)offset,SEEK_SET)!=(long)offset)
            goto cleanup;
    }
    error=offset?"Sound Blaster /dev/dsp unavailable or busy (use -m for silent playback)":
                 "Sound Blaster /dev/dsp unavailable or busy";
    dsp=open("/dev/dsp",O_WRONLY);
    if(dsp<0)goto cleanup;
    error="Sound Blaster refused 8000 Hz unsigned mono PCM";
    value=DSP_FMT_U8;
    if(ioctl(dsp,SNDCTL_DSP_SETFMT,&value)<0 || value!=DSP_FMT_U8)goto cleanup;
    value=1;
    if(ioctl(dsp,SNDCTL_DSP_CHANNELS,&value)<0 || value!=1)goto cleanup;
    value=RATE;
    if(ioctl(dsp,SNDCTL_DSP_SPEED,&value)<0 || value!=RATE)goto cleanup;
    if(ioctl(dsp,SNDCTL_DSP_GETBLKSIZE,&value)<0 || value<=0 || value>MAXBLOCK)goto cleanup;
    error="cannot start Sound Blaster worker";
    if(pipe(start)<0 || pipe(notice)<0)goto cleanup;
    worker=fork();
    if(worker<0)goto cleanup;
    if(!worker){
        close(start[1]);close(notice[0]);close(movie_fd);
        feed(pcm,dsp,start[0],notice[1],(unsigned)value,length,network);
    }
    gate=start[1];start[1]=-1;
    ready=notice[0];notice[0]=-1;
    error=0;
cleanup:
    close_fd(&start[0]);close_fd(&start[1]);close_fd(&notice[0]);close_fd(&notice[1]);
    close_fd(&dsp);close_fd(&pcm);
    return error;
}

int sound_start(void)
{
    void (*old_handler)(int)=signal(SIGPIPE,SIG_IGN);
    int ok=write(gate,"s",1)==1;
    if(old_handler!=SIG_ERR)signal(SIGPIPE,old_handler);
    close_fd(&gate);
    return ok;
}

/* 0 pending, 1 started, -1 worker closed without an acknowledgment. */
int sound_epoch(unsigned long *epoch)
{
    int n;
    fd_set set;
    struct timeval t={0,0};
    FD_ZERO(&set);FD_SET(ready,&set);
    n=select(ready+1,&set,0,0,&t);
    if(n<0 && errno==EINTR)return 0;
    if(!n)return 0;
    if(n>0)n=read(ready,epoch,sizeof(*epoch));
    close_fd(&ready);
    return n==(int)sizeof(*epoch)?1:-1;
}

/* Call during -h so an audio drain never stops servicing the window. */
int sound_poll(void)
{
    int status,ret;
    if(worker<0)return 1;
    ret=waitpid(worker,&status,WNOHANG);
    if(!ret || (ret<0 && errno==EINTR))return 0;
    worker=-1;
    return ret>0 && WIFEXITED(status) && WEXITSTATUS(status)==0?1:-1;
}

int sound_finish(int cancel)
{
    int status,ret;
    close_fd(&gate);
    if(worker<0){close_fd(&ready);return 1;}
    if(cancel)kill(worker,SIGTERM);
    /* Leave the ready pipe open until the worker has exited: a delayed
     * first-write acknowledgment must not bypass its DMA reset via SIGPIPE. */
    do ret=waitpid(worker,&status,0);while(ret<0 && errno==EINTR);
    worker=-1;close_fd(&ready);
    return cancel || (ret>0 && WIFEXITED(status) && WEXITSTATUS(status)==0);
}
