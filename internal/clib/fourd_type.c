/*
 * Mapping between the 4D SQL wire type names and FOURD_TYPE.
 */
#include "fourd_int.h"

FOURD_TYPE typeFromString(const char *type)
{
    static const struct {
        const char *name;
        FOURD_TYPE type;
    } map[] = {
        {"VK_BOOLEAN", VK_BOOLEAN}, {"VK_BYTE", VK_BYTE},
        {"VK_WORD", VK_WORD},       {"VK_LONG", VK_LONG},
        {"VK_LONG8", VK_LONG8},     {"VK_REAL", VK_REAL},
        {"VK_FLOAT", VK_FLOAT},     {"VK_TIME", VK_TIME},
        {"VK_TIMESTAMP", VK_TIMESTAMP},
        {"VK_DURATION", VK_DURATION},
        {"VK_TEXT", VK_TEXT},       {"VK_STRING", VK_STRING},
        {"VK_BLOB", VK_BLOB},       {"VK_IMAGE", VK_IMAGE},
        {"VK_BLOB_OBJ", VK_BLOB_OBJ},
    };
    size_t i;

    if (type == NULL)
        return VK_UNKNOW;
    while (*type == ' ' || *type == '\t')
        type++;
    for (i = 0; i < sizeof(map) / sizeof(map[0]); i++) {
        size_t length = strlen(map[i].name);

        if (strncmp(type, map[i].name, length) == 0 &&
            (type[length] == '\0' || type[length] == ' ' ||
             type[length] == '\t'))
            return map[i].type;
    }
    return VK_UNKNOW;
}

const char *stringFromType(FOURD_TYPE type)
{
    switch (type) {
    case VK_BOOLEAN:
        return "VK_BOOLEAN";
    case VK_BYTE:
        return "VK_BYTE";
    case VK_WORD:
        return "VK_WORD";
    case VK_LONG:
        return "VK_LONG";
    case VK_LONG8:
        return "VK_LONG8";
    case VK_REAL:
        return "VK_REAL";
    case VK_FLOAT:
        return "VK_FLOAT";
    case VK_TIME:
        return "VK_TIME";
    case VK_TIMESTAMP:
        return "VK_TIMESTAMP";
    case VK_DURATION:
        return "VK_DURATION";
    case VK_TEXT:
        return "VK_TEXT";
    case VK_STRING:
        return "VK_STRING";
    case VK_BLOB:
        return "VK_BLOB";
    case VK_IMAGE:
        return "VK_IMAGE";
    case VK_BLOB_OBJ:
        return "VK_BLOB_OBJ";
    default:
        return "VK_UNKNOW";
    }
}

/*
 * Return the fixed part of a type's encoding, -1 for a varying length type,
 * or 0 for an unknown type.
 */
int vk_sizeof(FOURD_TYPE type)
{
    switch (type) {
    case VK_BOOLEAN:
    case VK_BYTE:
    case VK_WORD:
        return 2;
    case VK_LONG:
        return 4;
    case VK_LONG8:
    case VK_REAL:
    case VK_DURATION:
    case VK_TIME:
    case VK_TIMESTAMP:
        return 8;
    case VK_FLOAT:
    case VK_TEXT:
    case VK_STRING:
    case VK_BLOB:
    case VK_IMAGE:
    case VK_BLOB_OBJ:
        return -1;
    default:
        return 0;
    }
}

FOURD_RESULT_TYPE resultTypeFromString(const char *type)
{
    if (type == NULL)
        return UNKNOW;
    while (*type == ' ' || *type == '\t')
        type++;
    if (strncmp(type, "Update-Count", 12) == 0)
        return UPDATE_COUNT;
    if (strncmp(type, "Result-Set", 10) == 0)
        return RESULT_SET;
    return UNKNOW;
}

const char *stringFromResultType(FOURD_RESULT_TYPE type)
{
    switch (type) {
    case UPDATE_COUNT:
        return "Update-Count";
    case RESULT_SET:
        return "Result-Set";
    default:
        return "Unknow";
    }
}
