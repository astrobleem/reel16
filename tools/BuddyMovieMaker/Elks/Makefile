# Native ELKS ia16 compiler and stock matching elks-libc must be on PATH.
CC = ia16-elf-gcc
OUT ?= build
CFLAGS = -Os -march=i8086 -mtune=i8086 -mcmodel=small -melks-libc -mregparmcall -Wall -Wextra
all: $(OUT)/buddy160
$(OUT)/buddy160: buddy.c backend.c backend.h sound.h cache.c walk.h runs.S
	mkdir -p $(OUT)
	$(CC) $(CFLAGS) -maout-heap=0x6000 -maout-stack=0x1000 buddy.c backend.c cache.c runs.S -o $@
# Original GPL synthetic WZR1 clip; the movie is identical for DOS and ELKS.
# Copy buddy160 and demo/MOVIE.WZD to ELKS; run buddy160 [-p] MOVIE.WZD.
# -p is opt-in, at most 60K frame data, with startup cost reported separately.
demo: $(OUT)/demo/MOVIE.WZD
$(OUT)/demo/MOVIE.WZD:
	mkdir -p $(OUT)
	python3 ../Cga/DEMO.PY $(OUT)/demo

pcmdemo: $(OUT)/demo/MOVIE.PCM
$(OUT)/demo/MOVIE.PCM: $(OUT)/demo/MOVIE.WZD
	python3 PCMDEMO.PY $< $@

reel16demo: $(OUT)/demo/MOVIE.R16
$(OUT)/demo/MOVIE.R16: $(OUT)/demo/MOVIE.WZD $(OUT)/demo/MOVIE.PCM
	python3 MUXPCM.PY $^ $@

.PHONY: all demo pcmdemo reel16demo

# Opt-in local-console VGA on real-mode ELKS; not a Nano-X window.
VGA_CRTC_REPEAT ?= 0
ifeq ($(VGA_CRTC_REPEAT),1)
VGA_CRTC_CFLAGS = -DREEL16_VGA_REPEAT=1
endif
ifeq ($(VGA_CRTC_REPEAT):$(VGA_386_WIDE),1:1)
VGA_CRTC_CFLAGS += -DREEL16_VGA_WIDE=1
endif
direct-vga: $(OUT)/reelfast
$(OUT)/reelfast: buddy.c backend.c backend.h sound.c sound.h reelhttp.c reelhttp.h cache.c walk.h runs.S vgarows.S
	mkdir -p $(OUT)
	$(CC) $(filter-out -mregparmcall,$(CFLAGS)) -DELKS=1 -DREEL16_DIRECT_VGA=1 $(VGA_CRTC_CFLAGS) \
	    -maout-heap=0x6000 -maout-stack=0x1000 \
	    buddy.c backend.c sound.c reelhttp.c cache.c runs.S vgarows.S -o $@
.PHONY: direct-vga

# NX is an optional client. Point MW to the src/ of a matching ELKS
# Microwindows build; neither a patched server nor a graphics device is needed
# in the client. -s, if used, saves the 8000 packed CGA pixel pairs.
nx: $(OUT)/reel16 $(OUT)/buddynx
$(OUT)/buddynx: $(OUT)/reel16
	cp $< $@
$(OUT)/reel16: buddy.c backend-nx.c backend.h sound.c sound.h reelhttp.c reelhttp.h cache.c walk.h runs.S $(MW)/lib/libnano-X.a
	mkdir -p $(OUT)
	$(CC) $(filter-out -mregparmcall,$(CFLAGS)) -DELKS=1 -DBUDDY_NANOX -I$(MW)/include \
	    -maout-heap=0x6000 -maout-stack=0x1000 \
	    buddy.c backend-nx.c sound.c reelhttp.c cache.c runs.S $(MW)/lib/libnano-X.a -o $@
.PHONY: nx

# Host-only: exercise the actual NX renderer and compare its output against
# the packed source. MOVIE may point at an existing R161/WZR1 demo.
HOSTCC ?= cc
check-nx-damage: $(OUT)/test-nx-damage
	$< $(MOVIE)
$(OUT)/test-nx-damage: test_nx_damage.c backend-nx.c walk.h backend.h
	mkdir -p $(OUT)
	$(HOSTCC) -O2 -ffunction-sections -fdata-sections -Wno-attributes \
	    -I$(MW)/include test_nx_damage.c -Wl,--gc-sections -o $@
.PHONY: check-nx-damage
