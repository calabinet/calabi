// Compatibility re-export: H.264 Annex B parsing now lives in the shared video layer.
export { splitNals, avcC, toAvcc, parseVideo, parseH264AccessUnit, type VideoUnit } from "../remote/video/h264.ts";
