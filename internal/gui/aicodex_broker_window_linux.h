#ifndef PIGEON_AICODEX_BROKER_WINDOW_LINUX_H
#define PIGEON_AICODEX_BROKER_WINDOW_LINUX_H

typedef struct PigeonLinuxBrokerWindow PigeonLinuxBrokerWindow;

enum {
    PIGEON_BROKER_UNKNOWN_FRAME,
    PIGEON_BROKER_MAIN_FRAME,
    PIGEON_BROKER_SUBFRAME,
};

enum {
    PIGEON_BROKER_BLOCK,
    PIGEON_BROKER_ALLOW,
    PIGEON_BROKER_COMPLETE,
};

PigeonLinuxBrokerWindow *pigeonLinuxBrokerCreate(void *owner, const char *id);
void pigeonLinuxBrokerShow(PigeonLinuxBrokerWindow *broker, const char *start);
void pigeonLinuxBrokerClose(PigeonLinuxBrokerWindow *broker);

#endif
