// Task #472 (2026-12-14): where the company's machine runs Hachi (hachi-hub.ts v11), every agent's skills are folders
// there, read by the model itself (hubSkillFoldersBlock): its own (skills/ in its folder), the company's shared ones
// (/data/shared/skills) and the built-in ones baked into the machine image. A person's page manages two of them, through
// the room and the machine's files door, and nothing else (`whose`):
// - "shared": the company's. Everyone in the workspace reads them and (task #482) changes them.
// - "own": the caller's own Main's skills/ (the Owner's /data/agent/skills, a Member's /data/people/p_<22>/skills). No
//   person ever reaches another's, and a pup's are its folder's skills/ (get_pup_file and the rest of the Files tab).
// The built-in ones are the machine image's, never changed from a page. Nothing of any of them is kept in the cloud.
// list_box_skills names one folder of skills/ (at skills/ itself also each skill's name and description, as agents are
// shown them); get_box_skill_file reads one file a chunk at a time (get_pup_file's answer); put_box_skill writes one whole
// skill (add_skill's files and limits: checkSkillUpload) into the folder its front matter's name gives (skillFolderOf),
// over the one there only with `replace` (one atomic folder exchange); delete_box_skill takes one skill's folder away.
// One path rule for every read and write of these skills (task #472 review), in the web, the cloud and the daemon alike:
// boxSkillPathOk. A path is relative to skills/ ("<folder>/<path in the skill>"): its folder is boxSkillFolderName's
// (hubDirName's rules, and none of the names the machine keeps for itself: "sessions", ".hachi", "node_modules", the
// staging prefix BOX_SKILL_STAGING_PREFIX), every other part hubDirName's, and its staged form ("skills/_staging-<8
// hex>/<path>", the deepest a put ever writes) a hubFilePath (at most HUB_DIR_PATH_PARTS_MAX parts, HUB_DIR_PATH_MAX
// bytes): so a skill that can be saved can be listed, opened and deleted. A file the backup leaves out (BOX_SKILL_UNBACKED:
// any part named auth.json or node_modules, cloud room-box-backup.ts EXCLUDE and the tar line's own) is never saved
// either, so what is kept is what is backed up (boxSkillFilesProblem).
// put_box_skill stages the whole skill first (skills/_staging-<8 hex>/<folder>/..., a folder whose top has no SKILL.md, so
// it is never listed as a skill, and the backup leaves it out), then one lane_file_op move puts it in place (exchange:
// with the one there, atomically), then the staging folder goes. A staging folder left by a put cut off is taken away by
// the next put once it is BOX_SKILL_STAGING_STALE_MS old.
import { array, boolean, enumOf, integer, object, optional, refine, string, type Infer } from "./schema.ts";
import { HUB_DIR_MAX, HUB_DIR_NAME_MAX_BYTES, HUB_DIR_PATH_MAX, HUB_PUP_SKILL_DESC_MAX, HUB_PUP_SKILL_NAME_MAX, HUB_PUP_SKILLS_MAX, boxSkillFolderName, boxSkillPathOk, hubDirEntry } from "./hachi-hub.ts";
import { SKILL_FILES_MAX, SKILL_MAX, type SkillUploadProblem } from "./custom-skills.ts";

/** A path relative to skills/ (boxSkillPathOk): list_box_skills' and get_box_skill_file's. */
export const boxSkillPath = refine(string({ min: 1, max: HUB_DIR_PATH_MAX, format: "box-skill-path" }), (v) => (boxSkillPathOk(v) ? null : "not a path of a skill on the company's machine"));
/**
 * Whether a whole skill (checkSkillUpload's files) can be kept in the folder `folder` on the machine: null when it can;
 * else what is wrong (reserved-name: the folder; box-path: the first file's path that is not boxSkillPathOk's).
 */
export function boxSkillFilesProblem(folder: string, files: readonly { path: string }[]): { problem: SkillUploadProblem; path: string } | null {
  if (!boxSkillFolderName(folder)) return { problem: "reserved-name", path: folder };
  for (const f of files) if (!boxSkillPathOk(`${folder}/${f.path}`)) return { problem: "box-path", path: f.path };
  return null;
}

/** Whose skills on the machine: the company's shared ones, or the caller's own Main's. */
export const BOX_SKILL_WHOSE = ["shared", "own"] as const;
export type BoxSkillWhose = (typeof BOX_SKILL_WHOSE)[number];
export const boxSkillWhose = enumOf(BOX_SKILL_WHOSE);
/** A skill's folder: one name in skills/ (boxSkillFolderName: hubDirName's rules, none the machine keeps for itself). */
export const boxSkillFolder = refine(string({ min: 1, max: HUB_DIR_NAME_MAX_BYTES, format: "box-skill-folder" }), (v) => (boxSkillFolderName(v) ? null : "not a folder name of skills/"));
/** One skill as agents are shown it (hubPupSkill): its folder, its name and its description, one line each. */
export const boxSkillSummary = object({ folder: boxSkillFolder, name: string({ min: 1, max: HUB_PUP_SKILL_NAME_MAX }), description: string({ min: 1, max: HUB_PUP_SKILL_DESC_MAX }) });
export type BoxSkillSummary = Infer<typeof boxSkillSummary>;
/**
 * list_box_skills' answer. `path`: the folder listed, inside skills/ ("": skills/ itself, which is an empty list when it
 * is not there yet). `items`: its folders, then its files, each by name (hubDirEntry; at most HUB_DIR_MAX, `more`: it
 * holds more). `skills` (skills/ itself only): of its first HUB_PUP_SKILLS_MAX folders by name, each that holds a plain
 * SKILL.md, as agents are shown it.
 */
export const boxSkillsList = object({
  whose: boxSkillWhose,
  path: string({ max: HUB_DIR_PATH_MAX }),
  items: array(hubDirEntry, { max: HUB_DIR_MAX }),
  more: boolean(),
  skills: optional(array(boxSkillSummary, { max: HUB_PUP_SKILLS_MAX })),
});
export type BoxSkillsList = Infer<typeof boxSkillsList>;
/** put_box_skill's answer: the folder the skill is in now, its files and their UTF-8 bytes. */
export const boxSkillSaved = object({ whose: boxSkillWhose, skill: boxSkillFolder, files: integer({ min: 1, max: SKILL_FILES_MAX }), size: integer({ min: 0, max: SKILL_MAX }) });
export type BoxSkillSaved = Infer<typeof boxSkillSaved>;
