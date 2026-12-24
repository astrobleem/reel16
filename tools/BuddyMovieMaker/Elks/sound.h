/* Optional unsigned 8-bit mono 8 kHz soundtrack for the Nano-X build. GPL-3.0. */
#ifndef BUDDY_SOUND_H
#define BUDDY_SOUND_H
#define SOUND_SAMPLES_PER_MS 8U
const char *sound_open(const char *path,unsigned long duration,int movie_fd,unsigned long offset,void *video_index,void *video_packet);
int sound_start(void);
int sound_epoch(unsigned long *epoch);
int sound_poll(void);
int sound_finish(int cancel);
#endif
