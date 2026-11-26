import { describe, expect, it } from "vitest";
import { initEquips, loadoutTemplate, presetFiles, registerOp, summarize, unregisterOp } from "./loadout";

const vanillaInit = `
class CustomMission: MissionServer
{
	override void StartingEquipSetup(PlayerBase player, bool clothesChosen)
	{
		EntityAI itemClothing;
		itemClothing = player.FindAttachmentBySlotName( "Body" );
		if ( itemClothing )
		{
			itemEnt = itemClothing.GetInventory().CreateInInventory( "BandageDressing" );
		}
	}
};`;

describe("loadout de spawn (spec §13.2)", () => {
  it("detecta o init.c que equipa o jogador", () => {
    expect(initEquips(vanillaInit)).toBe(true);
    expect(initEquips(vanillaInit.replace("CreateInInventory", "Print"))).toBe(false);
    expect(initEquips("/* StartingEquipSetup(p) { CreateInInventory } */")).toBe(false);
    expect(initEquips('void StartingEquipSetup(PlayerBase p, bool c)\n{\n\t// x.CreateInInventory("A");\n}')).toBe(false);
    expect(initEquips("")).toBe(false);
  });

  it("registra e remove arquivos em PlayerData.spawnGearPresetFiles", () => {
    const sem = { PlayerData: { disablePersonalLight: false } };
    expect(registerOp(sem, "custom/a.json")).toEqual({ op: "add", path: ["PlayerData"], key: "spawnGearPresetFiles", value: '["custom/a.json"]' });
    const com = { PlayerData: { spawnGearPresetFiles: ["custom/a.json"] } };
    expect(presetFiles(com)).toEqual(["custom/a.json"]);
    expect(registerOp(com, "custom/a.json")).toBeNull();
    expect(registerOp(com, "custom/b.json")).toEqual({ op: "append", path: ["PlayerData", "spawnGearPresetFiles"], value: '"custom/b.json"' });
    expect(unregisterOp(com, "custom/a.json").value).toBe("[]");
  });

  it("o modelo e um loadout valido", () => {
    const s = summarize(JSON.parse(loadoutTemplate("Padrão")));
    expect(s?.name).toBe("Padrão");
    expect(s?.slots.map((x) => x.slot)).toEqual(["Body", "Legs", "Feet"]);
    expect(s?.cargo).toEqual(["BandageDressing", "Chemlight_White"]);
  });
});
