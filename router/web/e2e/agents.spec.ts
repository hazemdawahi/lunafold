import { addsAndSignsIn, aLongList, anOldHub, aServerThatLacksIt, changesAndChangesBack, itsServerGoesOff, notReadyThere, onAServerThatIsOff, saysWhatWentWrong, signsInForAServer, signsInOnTheWay, startsFromItsPage, startsWithIt, theOldOneIsStillThere, trustNamesTheAgent, whenThisReplyEnds } from "./agents-cases.ts";
import { leaveApp, test } from "./fixtures.ts";
import { LAPTOP } from "./look.ts";

test.use({ ourSessions: true });

// Any agent switched on, in both phone browsers. agents.laptop.spec.ts has it on a laptop.

test("an agent is added, installed and signed in to, and turns to Ready by itself", async ({ page, mock, authenticator: _ }) => {
  await addsAndSignsIn(page, mock);
});

test("the sign-in of a server opens on a computer or is a line for its console, and Remove asks once", async ({ page, mock, authenticator: _ }) => {
  await signsInForAServer(page, mock);
});

test("what went wrong with an agent is one sentence", async ({ page, mock, authenticator: _ }) => {
  await saysWhatWentWrong(page, mock);
});

test("forty agents, a search without a result, a long name, and a name that looks like another", async ({ page, mock }) => {
  await aLongList(page, mock);
});

test("a session starts with another agent, and no pick changes another", async ({ page, mock }) => {
  await startsWithIt(page, mock);
});

test("an agent's own page starts a session with it", async ({ page, mock }) => {
  await startsFromItsPage(page, mock);
});

test("an agent that is not signed in on the picked machine says so, and where to go", async ({ page, mock }) => {
  await notReadyThere(page, mock);
});

test("the question about a folder's commands names the agent", async ({ page, mock, authenticator: _ }) => {
  await trustNamesTheAgent(page, mock);
});

test("another agent goes on with a conversation, on one page, and the first one comes back", async ({ page, mock }) => {
  test.slow();
  await changesAndChangesBack(page, mock);
});

test("a change waits for the reply to end, and can be taken back", async ({ page, mock }) => {
  await whenThisReplyEnds(page, mock);
});

test("a change that failed says why, and the first agent is still there", async ({ page, mock }) => {
  await theOldOneIsStillThere(page, mock);
});

test("the sign-in that a change needs stands in its question", async ({ page, mock }) => {
  await signsInOnTheWay(page, mock);
});

test("a server that is off starts for the change, and gets the agent that it lacks", async ({ page, mock, authenticator: _ }) => {
  await onAServerThatIsOff(page, mock);
});

test("a change stays when its server goes off, and one tap starts that", async ({ page, mock, authenticator: _ }) => {
  await itsServerGoesOff(page, mock);
});

test("a session can start with an agent on a server that is off and lacks it", async ({ page, mock }) => {
  await aServerThatLacksIt(page, mock);
});

test("a hub that knows no other agents: all as before", async ({ page, mock }) => {
  await anOldHub(page, mock);
});

test.describe("at laptop size", () => {
  test.use({ viewport: LAPTOP });

  test("an agent is added, and goes on with a conversation", async ({ page, mock, authenticator: _ }) => {
    test.slow();
    await addsAndSignsIn(page, mock);
    await leaveApp(page);
    await mock.reset();
    await changesAndChangesBack(page, mock);
  });
});
